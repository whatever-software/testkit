# testkit

The outside world, in memory, for Go tests that run a real
HTTP handler: S3, Slack, Resend and Discord, with nothing
leaving the process. Plus three small stand-in servers for
running a service on your own machine.

## Install

```sh
go get github.com/whatever-software/testkit@v0.1.0
```

Go 1.25 or newer.

## Example

```go
func TestSave(t *testing.T) {
  // stops when the test ends
  s3 := testkit.NewSpaces(t)
  // Slack, Resend, Discord
  out := testkit.NewOutside()

  app := NewApp(s3.Client(),
    out.Client())
  app.ServeHTTP(
    httptest.NewRecorder(),
    httptest.NewRequest(
      "POST", "/save", nil))

  _, ok := s3.Get("app/saved.json")
  if !ok {
    t.Fatal("nothing saved")
  }
  testkit.WaitFor(t, "the email",
    func() bool {
      return len(out.Mails()) == 1
    })
}
```

## In the package

- `Spaces`: path-style S3 behind `httptest`
  (aws-sdk-go v1 client from `Client()`). PUT, GET,
  HEAD, DELETE, ListObjectsV2 with real paging,
  `delimiter` and `CommonPrefixes`, a single-span `Range`,
  `If-None-Match: *` (412). Any bucket name; all share
  one set of objects. `RefusePuts`, `IgnoreIfNoneMatch`,
  `Asked`, `Served` for failure and cost tests.
  Anything else is a 501.
- `Outside`: an `http.RoundTripper` that keeps what is
  posted to slack.com, api.resend.com and Discord
  webhooks; Discord's bot API after `DiscordBot()`.
  `Handle(host, fn)` teaches it another host or makes a
  built-in fail. **Any other host is an error**, so new
  outbound calls fail the test.
- `WaitFor`: wait up to 5 s for something done on a
  goroutine.

## The stand-in servers

For docker compose or a terminal. Nothing is checked,
nothing leaves the machine. Build one image with
`docker build --build-arg TOOL=<name> .`

**s3stub**: S3, path style, objects as plain files.

```sh
go run github.com/whatever-software/testkit/cmd/s3stub@v0.1.0
```

- `PORT` (9090), `DATA` (/data): objects at
  `<DATA>/<bucket>/<key>`.
- `SEED`: a folder laid out like `DATA`; missing
  files are copied in at start, nothing is overwritten.
- Any key and secret. No signatures, versions,
  multipart.

**emailstub**: Resend's `POST /emails`, kept in memory;
`GET /` shows each email as an inbox would.

```sh
go run github.com/whatever-software/testkit/cmd/emailstub@v0.1.0
```

- `PORT` (5555). Point resend-go at it with
  `RESEND_BASE_URL=http://localhost:5555/`.
- A restart empties it. Any API key.

**loginstub**: an OpenID Connect provider:
authorization code with PKCE, EdDSA ID tokens.
You pick who to be: an admin or a member.

```sh
go run github.com/whatever-software/testkit/cmd/loginstub@v0.1.0
```

- `PORT` (4444), `ISSUER` (http://login:4444),
  `BROWSER_URL` (http://localhost:4444).
- Discovery, `/authorize`, `/token`, `/jwks`.
  Claims: sub, name, preferred_username, role.
- A fresh key at each start. No refresh tokens,
  userinfo, logout or client secrets.

## What it does not do

- Real S3 auth, versions, multipart, more than one
  object set.
- Any host but those above, unless taught.
- Run in production. It is for tests and local runs.

## Versions

v0.x: the API may change between minor versions.

## License

MIT, © 2026 Whatever Software LLC. See LICENSE.
