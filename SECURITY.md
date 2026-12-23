# Security Policy

## Security Guarantees

Ashline is designed to be local-first and minimal-privilege:

- **Zero payload:** The SDK, event schema, and CLI strictly exclude prompts, completions, message content, HTTP headers, and request/response bodies.
- **Zero outbound telemetry by default:** The Python SDK only writes metadata locally (`file` JSONL or `stdout`) and never makes network requests. The Go CLI never sends event data anywhere; its only optional network request is a single pull-only HTTP `GET` for the public model intelligence pack (which can be disabled completely with `--offline` or `--intel <file>`).
- **Never handles API keys:** LLM requests go directly from your application to your configured provider. Ashline never proxies requests, reads provider API keys, or requires credentials.

## Supported Versions

| Version | Supported |
| --- | --- |
| `0.1.x` | Yes |
| `< 0.1.0` | No |

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, report vulnerabilities privately through **GitHub Security Advisories**:

1. Open the repository's **Security** tab on GitHub:
   <https://github.com/jacqueskang/ashline/security/advisories/new>
2. Include a clear description of the issue, reproduction steps, affected component/version (Schema, Python SDK, Go CLI, or CI/release pipeline), and potential impact.

We aim to acknowledge reports within 3 business days and coordinate a fix and disclosure timeline with you. If the report involves accidental payload or secret leakage, please treat it as high severity.
