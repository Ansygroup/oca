import re
import unittest
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[1]


class IndexHtmlTests(unittest.TestCase):
    def test_index_html_renders_separate_stable_and_dev_sections(self):
        index_contents = (REPO_ROOT / "index.html").read_text()

        sections = (
            (
                "Stable Run Executables Scripts",
                "stable-run-scripts-list",
                "stableRunScripts",
                "scripts",
                "No stable run executables scripts found.",
            ),
            (
                "Dev Run Executables Scripts",
                "dev-run-scripts-list",
                "devRunScripts",
                "scripts-dev",
                "No dev run executables scripts found.",
            ),
            (
                "Windows Stable Release Executables",
                "stable-windows-download-list",
                "stableWindowsFiles",
                "windows",
                "No stable Windows executable files found.",
            ),
            (
                "Windows Dev Release Executables",
                "dev-windows-download-list",
                "devWindowsFiles",
                "windows-dev",
                "No dev Windows executable files found.",
            ),
            (
                "Linux Stable Release Executables",
                "stable-linux-download-list",
                "stableLinuxFiles",
                "linux",
                "No stable Linux executable files found.",
            ),
            (
                "Linux Dev Release Executables",
                "dev-linux-download-list",
                "devLinuxFiles",
                "linux-dev",
                "No dev Linux executable files found.",
            ),
            (
                "Linux Arm64 Stable Release Executables",
                "stable-linux-arm64-download-list",
                "stableLinuxArm64Files",
                "linux-arm64",
                "No stable Linux arm64 executable files found.",
            ),
            (
                "Linux Arm64 Dev Release Executables",
                "dev-linux-arm64-download-list",
                "devLinuxArm64Files",
                "linux-arm64-dev",
                "No dev Linux arm64 executable files found.",
            ),
        )

        for heading, list_id, files_var, base_path, empty_message in sections:
            with self.subTest(heading=heading):
                self.assertIn(heading, index_contents)
                self.assertIn(f'id="{list_id}"', index_contents)
                self.assertIn(f"const {files_var} = [];", index_contents)
                binding_match = re.search(
                    rf"const\s+([A-Za-z_$][\w$]*)\s*=\s*document\.getElementById\(\s*['\"]{re.escape(list_id)}['\"]\s*\)\s*;",
                    index_contents,
                )
                self.assertIsNotNone(
                    binding_match,
                    msg=f"Expected a DOM binding for #{list_id}",
                )

                bound_var = binding_match.group(1)
                self.assertRegex(
                    index_contents,
                    rf"populateList\(\s*{re.escape(bound_var)}\s*,\s*{files_var}\s*,\s*['\"]{re.escape(base_path)}['\"]\s*,\s*['\"]{re.escape(empty_message)}['\"]\s*\)\s*;",
                )

        self.assertRegex(
            index_contents,
            r"throw new Error\(\s*`populateList expected a target list element for \$\{basePath\}\.`\s*\);",
        )


if __name__ == "__main__":
    unittest.main()
