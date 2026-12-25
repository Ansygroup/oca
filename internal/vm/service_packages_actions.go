// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vm

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func normalizeDevelopmentServiceVersion(version string) string {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	return strings.TrimPrefix(version, "controllers-")
}

// Classify requests by prefix so a misspelled or unavailable development tag
// still resolves its artifact instead of reusing existing services.
func isRequestedDevelopmentServiceVersion(version string) bool {
	return strings.HasPrefix(normalizeDevelopmentServiceVersion(version), "dev-")
}

func isDevelopmentServiceVersion(version string) bool {
	return strings.HasPrefix(version, "dev-") && validateServicePackageVersion(version) == nil
}

type githubActionsArtifact struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Expired     bool   `json:"expired"`
	WorkflowRun struct {
		ID int64 `json:"id"`
	} `json:"workflow_run"`
}

func (w *servicePackageEnsureWorkflow) downloadDevelopmentPair(ctx context.Context, archivePath, manifestPath string) error {
	c := w.github
	// Actions artifact downloads require authentication even for public repositories.
	if c.resolveToken(ctx) == "" {
		return fmt.Errorf("development controller downloads require GitHub Actions read access; set GH_TOKEN or GITHUB_TOKEN, or run gh auth login")
	}
	releaseURL, err := c.manager.releaseAPIURL()
	if err != nil {
		return err
	}
	if !strings.HasSuffix(releaseURL, "/releases") {
		return fmt.Errorf("development controller downloads require a repository release API URL ending in /releases")
	}
	base := strings.TrimSuffix(releaseURL, "/releases") + "/actions/artifacts"
	name := "signed-controllers-" + w.version + "-" + w.platform
	selected, err := c.developmentArtifact(ctx, base, name)
	if err != nil {
		return err
	}
	run, err := c.developmentRun(ctx, base, selected)
	if err != nil {
		return err
	}
	servicePackageProgress(w.progress, "Downloading signed development controllers from GitHub Actions: %s", name)
	bundle := filepath.Join(filepath.Dir(archivePath), "actions-artifact.zip")
	// Actions uses the JSON API media type to obtain a redirect to the ZIP;
	// octet-stream is specific to the Releases asset download endpoint.
	downloadURL := fmt.Sprintf("%s/%d/zip", base, selected.ID)
	if err := c.downloadAsset(ctx, githubReleaseAsset{Name: name}, downloadURL, "application/vnd.github+json", bundle, w.progress); err != nil {
		return err
	}
	if err := extractDevelopmentPair(ctx, bundle, archivePath, manifestPath); err != nil {
		return err
	}
	data, err := readServicePackageManifest(manifestPath)
	if err != nil {
		return err
	}
	payload, err := verifyServicePackageEnvelope(data)
	if err != nil {
		return err
	}
	if payload.Build.PipelineID != strconv.FormatInt(run.ID, 10) || payload.Build.SourceCommit != run.HeadSHA || payload.Build.ProjectPath != run.Repository.FullName || payload.Build.System != "github-actions" {
		return fmt.Errorf("signed development provenance does not match the selected workflow run")
	}
	return nil
}

type githubDevelopmentRun struct {
	ID         int64  `json:"id"`
	Path       string `json:"path"`
	Event      string `json:"event"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HeadSHA    string `json:"head_sha"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

func (c *githubReleaseClient) developmentArtifact(ctx context.Context, base, name string) (githubActionsArtifact, error) {
	var selected githubActionsArtifact
	for page := 1; ; page++ {
		listURL, err := withGitHubPaginationQuery(base+"?name="+url.QueryEscape(name), page)
		if err != nil {
			return selected, err
		}
		var response struct {
			Artifacts []githubActionsArtifact `json:"artifacts"`
		}
		if err := c.fetchGitHubJSON(ctx, listURL, "list signed development controller artifacts", &response); err != nil {
			return selected, err
		}
		for _, artifact := range response.Artifacts {
			if artifact.Name == name && artifact.ID > selected.ID {
				selected = artifact
			}
		}
		if len(response.Artifacts) < 100 {
			break
		}
	}
	if selected.ID == 0 || selected.Expired {
		return selected, fmt.Errorf("signed development controller artifact %s is missing or expired; build a new controllers-dev tag (artifacts are retained for 30 days)", name)
	}
	return selected, nil
}

func (c *githubReleaseClient) developmentRun(ctx context.Context, base string, selected githubActionsArtifact) (githubDevelopmentRun, error) {
	var run githubDevelopmentRun

	if selected.WorkflowRun.ID <= 0 {
		return run, fmt.Errorf("development artifact has no workflow run")
	}
	runURL := strings.TrimSuffix(base, "/artifacts") + "/runs/" + strconv.FormatInt(selected.WorkflowRun.ID, 10)
	if err := c.fetchGitHubJSON(ctx, runURL, "get development controller workflow run", &run); err != nil {
		return run, err
	}
	if run.ID != selected.WorkflowRun.ID || run.Path != ".github/workflows/build-controllers-dev.yml" || run.Event != "push" || run.Status != "completed" || run.Conclusion != "success" || run.HeadSHA == "" || run.Repository.FullName == "" {
		return run, fmt.Errorf("development artifact must come from a completed successful build-controllers-dev.yml tag-push run; wait for the workflow to succeed")
	}
	return run, nil
}

// Actions wraps the archive and manifest in a ZIP. Extract only these two exact
// names into the verification staging directory, never paths supplied by the ZIP.
func extractDevelopmentPair(ctx context.Context, bundle, archivePath, manifestPath string) error {
	reader, err := zip.OpenReader(bundle)
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()
	expected := map[string]string{filepath.Base(archivePath): archivePath, filepath.Base(manifestPath): manifestPath}
	if len(reader.File) != len(expected) {
		return fmt.Errorf("development artifact must contain exactly the controller archive and signed manifest")
	}
	for _, entry := range reader.File {
		destination, ok := expected[entry.Name]
		if !ok || !entry.Mode().IsRegular() {
			return fmt.Errorf("unexpected development artifact entry %q", entry.Name)
		}
		delete(expected, entry.Name)
		if err := extractDevelopmentEntry(ctx, entry, destination); err != nil {
			return err
		}
	}
	return nil
}

func extractDevelopmentEntry(ctx context.Context, entry *zip.File, destination string) error {
	source, err := entry.Open()
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = output.Close() }()
	reader := io.Reader(serviceArchiveReader(func(data []byte) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		return source.Read(data)
	}))
	manifest := strings.HasSuffix(destination, servicePackageManifestSuffix)
	if manifest {
		reader = io.LimitReader(reader, maxServicePackageManifestBytes+1)
	}
	size, err := io.Copy(output, reader)
	if err != nil {
		return err
	}
	if manifest && size > maxServicePackageManifestBytes {
		return fmt.Errorf("signed service manifest exceeds size limit")
	}
	return output.Close()
}
