# Security Policy

## Local Analysis

- **Metadata-only analysis:** Ashline uses a limited set of fields from OTLP traces. Reports and diagnostics omit prompts, completions, message content, headers, and credentials. Configure content capture and export destinations in your OpenTelemetry pipeline. Input exports can already contain sensitive content.
- **Local execution:** The CLI analyzes traces on your machine. Its optional network access fetches public model intelligence. Use `--offline` or `--intel <file>` to disable the fetch.
- **Outside the request path:** Your application sends model requests through its own configured client. Ashline requires no provider credentials.

## Supported Versions

Use the latest CLI version from [GitHub Releases](https://github.com/jacqueskang/ashline/releases). The `0.5.x` Python SDK and JSONL interface remain available for historical use.

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately through **GitHub Security Advisories**:

1. Open the repository's **Security** tab on GitHub:
   <https://github.com/jacqueskang/ashline/security/advisories/new>
2. Include a clear description of the issue, reproduction steps, affected component/version (Go CLI, model intelligence, website, or CI/release pipeline), and potential impact.

We aim to acknowledge reports within 3 business days and coordinate a fix and disclosure timeline with you. If the report involves accidental payload or secret leakage, please treat it as high severity.
