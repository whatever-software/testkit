// Package testkit is the outside world, in memory, for tests that want to run a
// real handler rather than a piece of one.
//
// Two stand-ins: Spaces is as much of the S3 REST API as a small web service
// uses, served by a real httptest server so aws-sdk-go is exercised end to end
// rather than mocked out; Outside is an http.RoundTripper that answers for
// slack.com, api.resend.com and discord.com's webhooks (and its bot API, once
// asked) and keeps what it was handed. Nothing leaves the process.
//
// The runnable stand-in servers for local development — s3stub, emailstub and
// loginstub — are under cmd/.
package testkit

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	awss3 "github.com/aws/aws-sdk-go/service/s3"
)

// Bucket is the bucket name a ListObjectsV2 answer carries when the request
// names none. Spaces answers for any bucket name in the path: every name
// shares the one set of objects, so the code under test may use any
// bucket it is configured with.
const Bucket = "bucket"

// Spaces is an in-memory stand-in for S3-compatible storage (DigitalOcean
// Spaces and the like): path-style PUT, GET, HEAD, DELETE and ListObjectsV2 on
// one bucket. A PUT keeps its Content-Type for HEAD and GET to say, and a GET
// honours one Range of bytes (206, or 416 with InvalidRange). Anything else
// answers 501 rather than pretending, so a handler that grows a new S3 call
// fails loudly here instead of silently passing.
type Spaces struct {
	mu      sync.Mutex
	objects map[string][]byte
	types   map[string]string // the Content-Type each PUT said
	served  int64             // body bytes answered to GETs, for a test that a range reads only the range
	asked   int64             // GET, HEAD and list requests answered, for a test of how often the store is read
	srv     *httptest.Server
	refuse  func(key string) bool
	// ignoreIfNoneMatch makes a create-if-absent put write anyway, as a
	// store that does not honour the header would (IgnoreIfNoneMatch)
	ignoreIfNoneMatch bool
}

// IgnoreIfNoneMatch makes every PUT write regardless of its If-None-Match,
// the way a store that does not honour conditional writes answers — for a
// test that a create-if-absent caller does not lean on the condition alone.
func (s *Spaces) IgnoreIfNoneMatch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ignoreIfNoneMatch = true
}

// RefusePuts makes every PUT whose key the function picks fail with a 500,
// the way Spaces does when it is having a bad day — for testing what a
// handler does when the write it cannot do without does not happen.
func (s *Spaces) RefusePuts(match func(key string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse = match
}

// NewSpaces starts a Spaces server that shuts down when the test ends.
func NewSpaces(t *testing.T) *Spaces {
	t.Helper()
	s := &Spaces{objects: map[string][]byte{}, types: map[string]string{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

// URL is the endpoint this Spaces answers on, for a client built by hand.
func (s *Spaces) URL() string { return s.srv.URL }

// Client is an aws-sdk-go S3 client pointed at this Spaces, configured the way
// a real one for an S3-compatible service usually is — path-style against a
// custom endpoint — so the code under test cannot tell the difference.
func (s *Spaces) Client() *awss3.S3 {
	sess := session.Must(session.NewSession(&aws.Config{
		Region:           aws.String("us-east-1"),
		Endpoint:         aws.String(s.srv.URL),
		S3ForcePathStyle: aws.Bool(true),
		DisableSSL:       aws.Bool(true),
		Credentials:      credentials.NewStaticCredentials("test", "test", ""),
	}))
	return awss3.New(sess)
}

// Put writes an object directly, for seeding state a handler expects to find.
func (s *Spaces) Put(key string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = body
}

// PutJSON seeds an object from a Go value.
func (s *Spaces) PutJSON(t *testing.T, key string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("seeding %s: %v", key, err)
	}
	s.Put(key, raw)
}

// Get reads an object back, reporting whether it is there at all.
func (s *Spaces) Get(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key]
	return b, ok
}

// Keys is every stored key under a prefix, sorted, so assertions on what a
// handler wrote do not depend on map order.
func (s *Spaces) Keys(prefix string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Served is how many body bytes GETs have answered so far.
func (s *Spaces) Served() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.served
}

// Asked is how many reads (GET, HEAD and ListObjectsV2) have been answered
// so far, found or not — a request each, the way S3-compatible stores bill
// for them, for a test of how often the store is read.
func (s *Spaces) Asked() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked
}

// Type is the Content-Type the object was PUT with ("" for none).
func (s *Spaces) Type(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.types[key]
}

// Delete removes an object, for setting up a missing-object case.
func (s *Spaces) Delete(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	delete(s.types, key)
}

func (s *Spaces) serve(w http.ResponseWriter, r *http.Request) {
	// path style: /<bucket>/<key>; a list is GET /<bucket>?list-type=2, with
	// no trailing slash. Any bucket name is taken, all sharing one keyspace.
	_, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if r.Method == "GET" || r.Method == "HEAD" {
		s.mu.Lock()
		s.asked++
		s.mu.Unlock()
	}
	switch {
	case r.Method == "PUT":
		s.mu.Lock()
		refuse := s.refuse != nil && s.refuse(key)
		s.mu.Unlock()
		if refuse {
			w.WriteHeader(500)
			fmt.Fprint(w, `<Error><Code>InternalError</Code><Message>testkit.Spaces refused this put</Message></Error>`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		ignore := s.ignoreIfNoneMatch
		s.mu.Unlock()
		if r.Header.Get("If-None-Match") == "*" && !ignore {
			// a create-if-absent put (spaces.PutIfAbsent), answered as S3's
			// conditional writes answer it: looked at and written under one
			// lock, so two racing puts cannot both win
			s.mu.Lock()
			_, there := s.objects[key]
			if !there {
				s.objects[key] = body
			}
			s.mu.Unlock()
			if there {
				w.WriteHeader(412)
				fmt.Fprint(w, `<Error><Code>PreconditionFailed</Code><Message>At least one of the pre-conditions you specified did not hold</Message></Error>`)
				return
			}
		} else {
			s.Put(key, body)
		}
		s.mu.Lock()
		s.types[key] = r.Header.Get("Content-Type")
		s.mu.Unlock()
		w.WriteHeader(200)
	case r.Method == "DELETE":
		s.Delete(key)
		w.WriteHeader(204)
	case r.Method == "GET" && key == "" && r.URL.Query().Get("list-type") == "2":
		s.list(w, r)
	case r.Method == "GET" || r.Method == "HEAD":
		b, ok := s.Get(key)
		if !ok {
			w.WriteHeader(404)
			fmt.Fprint(w, `<Error><Code>NoSuchKey</Code><Message>no such key</Message></Error>`)
			return
		}
		if t := s.Type(key); t != "" {
			w.Header().Set("Content-Type", t)
		}
		code, part := 200, b
		if rng := r.Header.Get("Range"); rng != "" && r.Method == "GET" {
			from, to, ok := byteRange(rng, len(b))
			if !ok {
				w.WriteHeader(416)
				fmt.Fprint(w, `<Error><Code>InvalidRange</Code><Message>the requested range is not satisfiable</Message></Error>`)
				return
			}
			code, part = 206, b[from:to+1]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, len(b)))
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(part)))
		w.WriteHeader(code)
		if r.Method == "GET" {
			s.mu.Lock()
			s.served += int64(len(part))
			s.mu.Unlock()
			w.Write(part)
		}
	default:
		http.Error(w, "unsupported by testkit.Spaces: "+r.Method+" "+r.URL.String(), 501)
	}
}

// list answers ListObjectsV2. It honours max-keys and continuation tokens
// because the real thing does, and code that reads one page and assumes it is
// the whole bucket stops at 1,000 keys. A fake that always returns everything
// in one page cannot catch that class of bug.
func (s *Spaces) list(w http.ResponseWriter, r *http.Request) {
	type object struct {
		Key          string
		Size         int
		LastModified string
	}
	type commonPrefix struct {
		Prefix string
	}
	var res struct {
		XMLName               xml.Name `xml:"ListBucketResult"`
		Name                  string
		Prefix                string
		Delimiter             string `xml:",omitempty"`
		KeyCount              int
		MaxKeys               int
		IsTruncated           bool
		NextContinuationToken string `xml:",omitempty"`
		Contents              []object
		CommonPrefixes        []commonPrefix
	}
	q := r.URL.Query()
	res.Name, res.Prefix, res.Delimiter = Bucket, q.Get("prefix"), q.Get("delimiter")
	if b, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/"); b != "" {
		res.Name = b
	}

	// With a delimiter, keys that share the next "directory" under the prefix
	// roll up into one CommonPrefix and leave Contents — how the "folders"
	// under a prefix are found without reading every object.
	// Each entry is a key or a rolled-up prefix; both count against max-keys
	// and either can be the continuation token, as on the real thing.
	type entry struct {
		key, common string
	}
	var entries []entry
	seen := map[string]bool{}
	for _, k := range s.Keys(res.Prefix) {
		if res.Delimiter != "" {
			rest := k[len(res.Prefix):]
			if i := strings.Index(rest, res.Delimiter); i >= 0 {
				common := res.Prefix + rest[:i+len(res.Delimiter)]
				if !seen[common] {
					seen[common] = true
					entries = append(entries, entry{common: common})
				}
				continue
			}
		}
		entries = append(entries, entry{key: k})
	}
	if after := q.Get("continuation-token"); after != "" {
		for i, e := range entries {
			if e.key == after || e.common == after {
				entries = entries[i+1:]
				break
			}
		}
	}
	max := 1000
	if n, err := strconv.Atoi(q.Get("max-keys")); err == nil && n > 0 {
		max = n
	}
	res.MaxKeys = max
	if len(entries) > max {
		entries, res.IsTruncated = entries[:max], true
		last := entries[len(entries)-1]
		res.NextContinuationToken = last.key + last.common
	}
	for _, e := range entries {
		if e.common != "" {
			res.CommonPrefixes = append(res.CommonPrefixes, commonPrefix{e.common})
			continue
		}
		b, _ := s.Get(e.key)
		res.Contents = append(res.Contents, object{e.key, len(b), "2026-01-01T00:00:00.000Z"})
	}
	res.KeyCount = len(entries)
	w.Header().Set("Content-Type", "application/xml")
	xml.NewEncoder(w).Encode(res)
}

// WaitFor blocks until ok() is true, and fails the test if it never is.
//
// A notification that leaves on a goroutine, so the request can return
// without waiting for Slack or Resend, races a test that asserts on it
// immediately after the response.
func WaitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// byteRange reads one "bytes=a-b", "bytes=a-" or "bytes=-n" against size.
func byteRange(h string, size int) (int, int, bool) {
	spec, ok := strings.CutPrefix(h, "bytes=")
	if !ok || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	a, b, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, 0, false
	}
	var from, to int
	if a == "" {
		n, err := strconv.Atoi(b)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		from, to = max(size-n, 0), size-1
	} else {
		f, err := strconv.Atoi(a)
		if err != nil {
			return 0, 0, false
		}
		from, to = f, size-1
		if b != "" {
			t, err := strconv.Atoi(b)
			if err != nil || t < f {
				return 0, 0, false
			}
			to = min(t, size-1)
		}
	}
	if from >= size || from < 0 {
		return 0, 0, false
	}
	return from, to, true
}
