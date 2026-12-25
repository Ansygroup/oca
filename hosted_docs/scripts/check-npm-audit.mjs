// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {spawnSync} from 'node:child_process';

const audit = spawnSync('npm', ['audit', '--json'], {
  encoding: 'utf8',
  maxBuffer: 10 * 1024 * 1024,
});

if (audit.error) {
  throw audit.error;
}

let report;
try {
  report = JSON.parse(audit.stdout);
} catch (error) {
  console.error(audit.stderr || audit.stdout);
  throw new Error(`npm audit did not return valid JSON: ${error.message}`);
}

if (audit.status !== 0 && audit.status !== 1) {
  console.error(audit.stderr || audit.stdout);
  throw new Error(`npm audit failed with exit code ${audit.status}`);
}

const vulnerabilities = Object.entries(report.vulnerabilities ?? {});
if (audit.status !== 0 || vulnerabilities.length > 0) {
  console.error('npm audit found vulnerabilities:');
  for (const [packageName, vulnerability] of vulnerabilities) {
    console.error(`- ${packageName}: ${vulnerability.severity}`);
    for (const advisory of vulnerability.via ?? []) {
      if (typeof advisory !== 'string') {
        console.error(`  ${advisory.title} (${advisory.url ?? 'no URL'})`);
      }
    }
  }
  if (vulnerabilities.length === 0) {
    console.error(audit.stderr || audit.stdout);
  }
  process.exit(1);
}

console.log('npm audit found no vulnerabilities.');
