# Changelog

## v0.1.0

- First release: `Spaces` (in-memory S3 behind httptest), `Outside`
  (a RoundTripper for Slack, Resend and Discord), `WaitFor`.
- Three runnable stand-in servers: `cmd/s3stub`, `cmd/emailstub`,
  `cmd/loginstub`, with a Dockerfile to build any of them.
