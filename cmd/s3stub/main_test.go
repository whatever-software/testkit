package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/s3"
)

// The stub as a service's own SDK sees it: put, get, head, a missing key, and
// a prefix listed a page at a time.
func TestTheStubAnswersWhatTheSDKAsks(t *testing.T) {
	srv := httptest.NewServer(&store{dir: t.TempDir()})
	defer srv.Close()
	c := s3.New(session.Must(session.NewSession(&aws.Config{
		Region: aws.String("us-east-1"), Endpoint: aws.String(srv.URL),
		S3ForcePathStyle: aws.Bool(true), DisableSSL: aws.Bool(true),
		Credentials: credentials.NewStaticCredentials("local", "local", ""),
	})))
	b := aws.String("example")

	for i := 0; i < 5; i++ {
		if _, err := c.PutObject(&s3.PutObjectInput{Bucket: b, Key: aws.String(fmt.Sprintf("orders/%d.json", i)),
			Body: bytes.NewReader([]byte(`{"n":1}`)), ContentType: aws.String("application/json")}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.PutObject(&s3.PutObjectInput{Bucket: b, Key: aws.String("other/x"), Body: bytes.NewReader(nil)}); err != nil {
		t.Fatal(err)
	}

	got, err := c.GetObject(&s3.GetObjectInput{Bucket: b, Key: aws.String("orders/3.json")})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(got.Body)
	if string(body) != `{"n":1}` || aws.StringValue(got.ContentType) != "application/json" {
		t.Errorf("get: %q %q", body, aws.StringValue(got.ContentType))
	}

	head, err := c.HeadObject(&s3.HeadObjectInput{Bucket: b, Key: aws.String("orders/3.json")})
	if err != nil || aws.Int64Value(head.ContentLength) != 7 {
		t.Errorf("head: %v %v", head, err)
	}

	_, err = c.GetObject(&s3.GetObjectInput{Bucket: b, Key: aws.String("orders/nope.json")})
	if e, ok := err.(awserr.Error); !ok || e.Code() != s3.ErrCodeNoSuchKey {
		t.Errorf("a missing key: %v", err)
	}

	var keys []string
	pages := 0
	err = c.ListObjectsV2Pages(&s3.ListObjectsV2Input{Bucket: b, Prefix: aws.String("orders/"), MaxKeys: aws.Int64(2)},
		func(p *s3.ListObjectsV2Output, last bool) bool {
			pages++
			for _, o := range p.Contents {
				keys = append(keys, aws.StringValue(o.Key))
			}
			return true
		})
	if err != nil || pages != 3 || fmt.Sprint(keys) != "[orders/0.json orders/1.json orders/2.json orders/3.json orders/4.json]" {
		t.Errorf("list: %d pages, %v, %v", pages, keys, err)
	}
}

// A seed fills what is missing and leaves what is there.
func TestTheSeedFillsOnlyWhatIsMissing(t *testing.T) {
	seed, dir := t.TempDir(), t.TempDir()
	_ = write(seed+"/bucket/a.json", []byte("seed a"))
	_ = write(seed+"/bucket/b/c.json", []byte("seed c"))
	_ = write(dir+"/bucket/a.json", []byte("kept"))
	n, err := seedFrom(seed, dir)
	if err != nil || n != 1 {
		t.Fatalf("seeded %d: %v", n, err)
	}
	if b, _ := os.ReadFile(dir + "/bucket/a.json"); string(b) != "kept" {
		t.Errorf("a.json: %q", b)
	}
	if b, _ := os.ReadFile(dir + "/bucket/b/c.json"); string(b) != "seed c" {
		t.Errorf("c.json: %q", b)
	}
}
