# Security and responsible testing

MockStudio is for authorized development and sandbox testing. Both servers bind to loopback by design. Admin API uses a bearer token and verifies the local Host header. Remote outbound traffic is disabled unless explicitly enabled with `--allow-remote`; redirects are not followed. Mock endpoints themselves intentionally do not require admin credentials.

Record mode forwards incoming headers and stores text bodies and response headers locally. Do not use real credentials, card data, customer data, or production systems. Workspace exports contain raw data and may contain secrets; review before sharing. Files are created with owner-only permissions, but no encryption at rest is implemented. Keep the token private. Reset cannot recall transmitted webhooks.

Report issues privately to the project maintainer. No public license is granted by this delivery.
