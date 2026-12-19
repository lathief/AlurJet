# Security Policy

## Supported Versions

| Version | Supported |
|---|---|
| `0.1.x` | Yes |

## Reporting a Vulnerability

Please **do not** report security vulnerabilities through public GitHub issues.

Instead, report vulnerabilities privately via GitHub Security Advisories ("Report a vulnerability" in the Security tab of this repository) or by contacting the maintainer directly. Include:

- A description of the vulnerability and its potential impact.
- Minimal reproduction steps or proof-of-concept (without real credentials or private payloads).
- Suggested remediation if you have one.

We aim to acknowledge reports within 72 hours and provide an assessment or fix timeline as soon as possible.

## Security Boundaries in v0.1.0

Please review [docs/operations/security.md](docs/operations/security.md) before deploying:

- **SSRF & Outbound Defense:** Target origins must match `ALURJET_ALLOWED_ORIGINS` (HTTPS required outside `ALURJET_DEV_PRIVATE_ORIGIN`), redirects are rejected, and dialed IPs are checked against an explicit private/loopback/link-local/CGNAT/multicast/reserved CIDR blocklist.
- **Secret Handling:** Admin keys, webhook tokens, and `ALURJET_FLOW_*` target header values support `*_FILE` loading, are never stored in `executions` or returned by API responses, and are redacted from logs.
- **Known v0.1.0 Non-Goals:** Inbound webhook HMAC verification, DB-managed rotating tokens, and built-in auth brute-force rate limiting are scheduled for `v0.2.0+`. Place AlurJet behind TLS termination and reverse-proxy rate limiting outside local demos, and avoid sending sensitive production payloads before full security review.
