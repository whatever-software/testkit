# Changelog

## Unreleased

- Tests only: `Spaces.PutJSON` and `Spaces.URL` have a test
  of their own.
- README only: the example wrapped to read on a phone
  without scrolling sideways, and it drives the handler
  so it compiles as written; the Go version it needs;
  "a single-span `Range`" for what was "one byte".

## v0.1.0

- First release: `Spaces` (in-memory S3 behind httptest), `Outside`
  (a RoundTripper for Slack, Resend and Discord), `WaitFor`.
- Three runnable stand-in servers: `cmd/s3stub`, `cmd/emailstub`,
  `cmd/loginstub`, with a Dockerfile to build any of them.
