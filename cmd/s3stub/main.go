// s3stub is a small stand-in for S3 (or an S3-compatible store such as
// DigitalOcean Spaces) for running a service on your own machine: start it
// beside the service (in docker compose, say) and point the service's S3
// client at it, path style.
//
// It answers only what a small service asks of S3, path style
// (http://host/<bucket>/<key>), and takes any key and secret:
//
//	PUT    /<bucket>/<key>                  store an object (its Content-Type kept)
//	GET    /<bucket>/<key>                  read it back
//	HEAD   /<bucket>/<key>                  its size and type
//	DELETE /<bucket>/<key>                  remove it
//	GET    /<bucket>?list-type=2&prefix=…   ListObjectsV2: max-keys, continuation-token, start-after
//
// Every bucket exists. Objects are plain files under DATA (default /data):
// <DATA>/<bucket>/<key>, with the type beside them under <DATA>/.types/, so an
// object can be opened straight from the folder. Nothing else of S3
// is here — no signatures checked, no versions, no multipart.
//
// SEED, when set, is a folder laid out as DATA is: at start each file in it
// that DATA does not have yet is copied in, and nothing DATA has is touched.
//
// PORT is the port to listen on (default 9090).
package main

import (
	"encoding/xml"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func main() {
	dir := env("DATA", "/data")
	addr := ":" + env("PORT", "9090")
	if seed := os.Getenv("SEED"); seed != "" {
		n, err := seedFrom(seed, dir)
		if err != nil {
			log.Fatalf("s3stub: seed: %v", err)
		}
		log.Printf("s3stub: %d objects seeded from %s", n, seed)
	}
	log.Printf("s3stub: objects under %s, listening on %s", dir, addr)
	log.Fatal(http.ListenAndServe(addr, &store{dir: dir}))
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

type store struct{ dir string }

func (s *store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket == "" || bucket == ".types" || strings.Contains(key, "..") {
		fail(w, http.StatusBadRequest, "InvalidRequest")
		return
	}
	if key == "" {
		if r.Method == http.MethodGet {
			s.list(w, r, bucket)
			return
		}
		w.WriteHeader(http.StatusOK) // a bucket: every one exists
		return
	}
	file := filepath.Join(s.dir, bucket, filepath.FromSlash(key))
	typ := filepath.Join(s.dir, ".types", bucket, filepath.FromSlash(key))
	switch r.Method {
	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err == nil {
			err = write(file, body)
		}
		if err == nil {
			err = write(typ, []byte(r.Header.Get("Content-Type")))
		}
		if err != nil {
			log.Printf("s3stub: put %s/%s: %v", bucket, key, err)
			fail(w, http.StatusInternalServerError, "InternalError")
			return
		}
		w.Header().Set("ETag", `"stub"`)
		w.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		body, err := os.ReadFile(file)
		if err != nil {
			fail(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		if t, _ := os.ReadFile(typ); len(t) > 0 {
			w.Header().Set("Content-Type", string(t))
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Header().Set("ETag", `"stub"`)
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(body)
		}
	case http.MethodDelete:
		_ = os.Remove(file)
		_ = os.Remove(typ)
		w.WriteHeader(http.StatusNoContent)
	default:
		fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// seedFrom copies every file under seed that dir does not have yet.
func seedFrom(seed, dir string) (int, error) {
	n := 0
	err := filepath.WalkDir(seed, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(seed, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dir, rel)
		if _, err := os.Stat(to); err == nil {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		n++
		return write(to, body)
	})
	return n, err
}

func write(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o644)
}

type object struct {
	Key          string
	LastModified string
	ETag         string
	Size         int64
}

type listResult struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	Name                  string
	Prefix                string
	KeyCount              int
	MaxKeys               int
	IsTruncated           bool
	NextContinuationToken string   `xml:",omitempty"`
	Contents              []object `xml:"Contents"`
}

// list is ListObjectsV2, keys in order, a page at a time: the continuation
// token is simply the last key of the page before.
func (s *store) list(w http.ResponseWriter, r *http.Request, bucket string) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	max := 1000
	if n, err := strconv.Atoi(q.Get("max-keys")); err == nil && n >= 0 && n < max {
		max = n
	}
	after := q.Get("start-after")
	if t := q.Get("continuation-token"); t != "" {
		after = t
	}
	root := filepath.Join(s.dir, bucket)
	var all []object
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		key := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		if !strings.HasPrefix(key, prefix) || key <= after {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		all = append(all, object{Key: key, LastModified: info.ModTime().UTC().Format(time.RFC3339), ETag: `"stub"`, Size: info.Size()})
		return nil
	})
	sort.Slice(all, func(i, j int) bool { return all[i].Key < all[j].Key })
	out := listResult{Name: bucket, Prefix: prefix, MaxKeys: max}
	if len(all) > max {
		out.IsTruncated = true
		all = all[:max]
		if max > 0 {
			out.NextContinuationToken = all[max-1].Key
		}
	}
	out.Contents, out.KeyCount = all, len(all)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(out)
}

func fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header + "<Error><Code>" + code + "</Code></Error>"))
}
