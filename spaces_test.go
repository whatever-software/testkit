package testkit

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	awss3 "github.com/aws/aws-sdk-go/service/s3"
)

func put(t *testing.T, c *awss3.S3, bucket, key, body, typ string) error {
	t.Helper()
	in := &awss3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: bytes.NewReader([]byte(body))}
	if typ != "" {
		in.ContentType = aws.String(typ)
	}
	_, err := c.PutObject(in)
	return err
}

// The SDK's own calls, end to end: put, get, head, a missing key, a delete.
func TestSpacesAnswersTheSDK(t *testing.T) {
	s := NewSpaces(t)
	c := s.Client()
	if err := put(t, c, Bucket, "a/b.json", `{"n":1}`, "application/json"); err != nil {
		t.Fatal(err)
	}
	if b, ok := s.Get("a/b.json"); !ok || string(b) != `{"n":1}` || s.Type("a/b.json") != "application/json" {
		t.Fatalf("kept %q %v %q", b, ok, s.Type("a/b.json"))
	}
	out, err := c.GetObject(&awss3.GetObjectInput{Bucket: aws.String(Bucket), Key: aws.String("a/b.json")})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(out.Body)
	if string(body) != `{"n":1}` || aws.StringValue(out.ContentType) != "application/json" {
		t.Fatalf("get %q %q", body, aws.StringValue(out.ContentType))
	}
	head, err := c.HeadObject(&awss3.HeadObjectInput{Bucket: aws.String(Bucket), Key: aws.String("a/b.json")})
	if err != nil || aws.Int64Value(head.ContentLength) != 7 {
		t.Fatalf("head %v %v", head, err)
	}
	_, err = c.GetObject(&awss3.GetObjectInput{Bucket: aws.String(Bucket), Key: aws.String("nope")})
	if e, ok := err.(awserr.Error); !ok || e.Code() != awss3.ErrCodeNoSuchKey {
		t.Fatalf("missing: %v", err)
	}
	if _, err := c.DeleteObject(&awss3.DeleteObjectInput{Bucket: aws.String(Bucket), Key: aws.String("a/b.json")}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("a/b.json"); ok {
		t.Fatal("still there after delete")
	}
	if s.Asked() != 3 || s.Served() != 7 {
		t.Fatalf("asked %d, served %d", s.Asked(), s.Served())
	}
}

// Any bucket name is taken, and they all share one set of objects.
func TestSpacesTakesAnyBucketName(t *testing.T) {
	s := NewSpaces(t)
	c := s.Client()
	if err := put(t, c, "my-bucket", "k", "v", ""); err != nil {
		t.Fatal(err)
	}
	if b, ok := s.Get("k"); !ok || string(b) != "v" {
		t.Fatalf("kept %q %v", b, ok)
	}
	out, err := c.ListObjectsV2(&awss3.ListObjectsV2Input{Bucket: aws.String("my-bucket")})
	if err != nil || aws.StringValue(out.Name) != "my-bucket" || len(out.Contents) != 1 {
		t.Fatalf("list %v %v", out, err)
	}
}

// A list is paged, and a delimiter rolls keys up into common prefixes.
func TestSpacesListsAPageAtATime(t *testing.T) {
	s := NewSpaces(t)
	c := s.Client()
	for i := 0; i < 5; i++ {
		s.Put(fmt.Sprintf("p/%d.json", i), []byte("x"))
	}
	s.Put("p/dir/a", []byte("x"))
	s.Put("p/dir/b", []byte("x"))
	s.Put("q/other", []byte("x"))

	var keys []string
	pages := 0
	err := c.ListObjectsV2Pages(&awss3.ListObjectsV2Input{Bucket: aws.String(Bucket), Prefix: aws.String("p/"), MaxKeys: aws.Int64(2)},
		func(p *awss3.ListObjectsV2Output, _ bool) bool {
			pages++
			for _, o := range p.Contents {
				keys = append(keys, aws.StringValue(o.Key))
			}
			return true
		})
	if err != nil || pages != 4 || len(keys) != 7 {
		t.Fatalf("%d pages, %v, %v", pages, keys, err)
	}

	var common []string
	keys = nil
	err = c.ListObjectsV2Pages(&awss3.ListObjectsV2Input{Bucket: aws.String(Bucket), Prefix: aws.String("p/"), Delimiter: aws.String("/"), MaxKeys: aws.Int64(4)},
		func(p *awss3.ListObjectsV2Output, _ bool) bool {
			for _, o := range p.Contents {
				keys = append(keys, aws.StringValue(o.Key))
			}
			for _, cp := range p.CommonPrefixes {
				common = append(common, aws.StringValue(cp.Prefix))
			}
			return true
		})
	if err != nil || len(keys) != 5 || fmt.Sprint(common) != "[p/dir/]" {
		t.Fatalf("keys %v, common %v, %v", keys, common, err)
	}
}

// One range of bytes, or a 416 for one that cannot be served.
func TestSpacesServesARange(t *testing.T) {
	s := NewSpaces(t)
	c := s.Client()
	s.Put("clip", []byte("0123456789"))
	for rng, want := range map[string]string{"bytes=2-4": "234", "bytes=7-": "789", "bytes=-3": "789", "bytes=8-100": "89"} {
		out, err := c.GetObject(&awss3.GetObjectInput{Bucket: aws.String(Bucket), Key: aws.String("clip"), Range: aws.String(rng)})
		if err != nil {
			t.Fatalf("%s: %v", rng, err)
		}
		b, _ := io.ReadAll(out.Body)
		if string(b) != want {
			t.Errorf("%s: %q, want %q", rng, b, want)
		}
	}
	_, err := c.GetObject(&awss3.GetObjectInput{Bucket: aws.String(Bucket), Key: aws.String("clip"), Range: aws.String("bytes=20-")})
	if e, ok := err.(awserr.RequestFailure); !ok || e.StatusCode() != 416 {
		t.Fatalf("out of range: %v", err)
	}
}

// If-None-Match: * is honoured (412 for a key that is there), until told not
// to be; and a refused put is a 500.
func TestSpacesConditionalAndRefusedPuts(t *testing.T) {
	s := NewSpaces(t)
	c := s.Client()
	putIfAbsent := func(body string) error {
		req, _ := c.PutObjectRequest(&awss3.PutObjectInput{Bucket: aws.String(Bucket), Key: aws.String("once"), Body: bytes.NewReader([]byte(body))})
		req.HTTPRequest.Header.Set("If-None-Match", "*")
		return req.Send()
	}
	if err := putIfAbsent("first"); err != nil {
		t.Fatal(err)
	}
	if err := putIfAbsent("second"); err == nil {
		t.Fatal("a second create-if-absent was taken")
	} else if e, ok := err.(awserr.RequestFailure); !ok || e.StatusCode() != 412 {
		t.Fatalf("second: %v", err)
	}
	s.IgnoreIfNoneMatch()
	if err := putIfAbsent("third"); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.Get("once"); string(b) != "third" {
		t.Fatalf("kept %q", b)
	}
	s.RefusePuts(func(key string) bool { return strings.HasPrefix(key, "no/") })
	if err := put(t, c, Bucket, "no/x", "x", ""); err == nil {
		t.Fatal("a refused put was taken")
	}
	if err := put(t, c, Bucket, "yes/x", "x", ""); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(s.Keys("")) != "[once yes/x]" {
		t.Fatalf("keys %v", s.Keys(""))
	}
}

// PutJSON seeds an object the code under test reads, and URL is the
// endpoint for a client built by hand.
func TestSpacesSeedsJSONForAClientBuiltOnItsURL(t *testing.T) {
	s := NewSpaces(t)
	s.PutJSON(t, "app/config.json", map[string]int{"n": 2})
	sess := session.Must(session.NewSession(&aws.Config{
		Region: aws.String("us-east-1"), Endpoint: aws.String(s.URL()), S3ForcePathStyle: aws.Bool(true),
		Credentials: credentials.NewStaticCredentials("k", "s", ""),
	}))
	out, err := awss3.New(sess).GetObject(&awss3.GetObjectInput{Bucket: aws.String("any"), Key: aws.String("app/config.json")})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(out.Body)
	if string(body) != `{"n":2}` {
		t.Fatalf("got %q", body)
	}
}
