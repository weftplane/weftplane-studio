# Security Policy

## Reporting a vulnerability

Please do **not** report vulnerabilities through public GitHub issues.

Use GitHub's [private vulnerability reporting](https://docs.github.com/en/code-security/security-advisories/guidance-on-reporting-and-writing-information-about-vulnerabilities/privately-reporting-a-security-vulnerability) on this repository:

<https://github.com/weftplane/weftplane-studio/security/advisories/new>

Include a description of the issue, the steps or code to reproduce it, affected versions/paths, and any known impact. You will receive a response and can collaborate on a fix privately; credit is given at your discretion.

## Scope notes

- Supply-chain hardening: workflows use least-privilege permissions and SHA-pinned third-party actions; `pull_request_target` workflows are not used.
- Never include secrets, keys, or credentials in issues, pull requests, or the repository itself.
