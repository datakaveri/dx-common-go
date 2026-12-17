package s3_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/storage"
	"github.com/datakaveri/dx-common-go/platform/storage/s3"
	"github.com/datakaveri/dx-common-go/platform/storage/storagetest"
)

// TestConformance runs the shared suite against a real S3-compatible server
// when DX_TEST_S3_ENDPOINT is set (e.g. a MinIO at 127.0.0.1:9000, with
// DX_TEST_S3_ACCESS_KEY, DX_TEST_S3_SECRET_KEY and an existing DX_TEST_S3_BUCKET).
func TestConformance(t *testing.T) {
	endpoint := os.Getenv("DX_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("DX_TEST_S3_ENDPOINT not set")
	}
	storagetest.Run(t, func(t *testing.T) storage.Store {
		s, err := s3.Open(s3.Config{
			Endpoint: endpoint, Bucket: os.Getenv("DX_TEST_S3_BUCKET"),
			AccessKeyID: os.Getenv("DX_TEST_S3_ACCESS_KEY"), SecretAccessKey: os.Getenv("DX_TEST_S3_SECRET_KEY"),
			ForcePathStyle: true,
		})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		return s
	})
}

// The driver copies its Config into the older client field by field, so a
// field it forgets is silently ignored. This pins that public_endpoint
// reaches the presigner across GET, PUT, and multipart part uploads: signing is
// offline, so no server is needed.
func TestPresignedURLsNamePublicEndpoint(t *testing.T) {
	base := s3.Config{
		Endpoint: "http://minio:9000", Bucket: "b",
		AccessKeyID: "k", SecretAccessKey: "s", ForcePathStyle: true,
	}
	tests := []struct {
		name     string
		public   string
		wantHost string
	}{
		{name: "unset keeps the service endpoint", public: "", wantHost: "minio:9000"},
		{name: "set names the public endpoint", public: "http://localhost:9002", wantHost: "localhost:9002"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base
			cfg.PublicEndpoint = tt.public
			st, err := s3.Open(cfg)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			for name, presign := range map[string]func() (string, error){
				"get": func() (string, error) { return st.PresignGet(context.Background(), "k1", time.Minute) },
				"put": func() (string, error) {
					return st.PresignPut(context.Background(), "k1", "text/plain", time.Minute)
				},
				"upload-part": func() (string, error) {
					return st.PresignUploadPart(context.Background(), "k1", "up-99", 3, time.Minute)
				},
			} {
				raw, err := presign()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				u, err := url.Parse(raw)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if u.Host != tt.wantHost {
					t.Errorf("%s URL host = %q, want %q (%s)", name, u.Host, tt.wantHost, raw)
				}
				if name == "upload-part" {
					q := u.Query()
					if q.Get("uploadId") != "up-99" || q.Get("partNumber") != "3" {
						t.Errorf("upload-part query = %v, want uploadId=up-99 and partNumber=3", q)
					}
				}
			}
		})
	}
}

type recordedS3Request struct {
	method      string
	path        string
	query       url.Values
	contentType string
	body        []byte
}

// mockS3Server speaks enough S3 path-style XML/HTTP for unit-testing Store
// through the real AWS SDK v2 client without needing Docker/MinIO.
type mockS3Server struct {
	srv     *httptest.Server
	mu      sync.Mutex
	reqs    []recordedS3Request
	handler func(w http.ResponseWriter, r *http.Request, body []byte)
}

func newMockS3Server(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *mockS3Server {
	t.Helper()
	m := &mockS3Server{handler: handler}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.reqs = append(m.reqs, recordedS3Request{
			method:      r.Method,
			path:        r.URL.Path,
			query:       r.URL.Query(),
			contentType: r.Header.Get("Content-Type"),
			body:        body,
		})
		m.mu.Unlock()
		m.handler(w, r, body)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockS3Server) requests() []recordedS3Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]recordedS3Request, len(m.reqs))
	copy(out, m.reqs)
	return out
}

func openMockStore(t *testing.T, srv *mockS3Server) *s3.Store {
	t.Helper()
	st, err := s3.Open(s3.Config{
		Endpoint:        srv.srv.URL,
		Region:          "us-east-1",
		AccessKeyID:     "test-key",
		SecretAccessKey: "test-secret",
		Bucket:          "test-bucket",
		ForcePathStyle:  true,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return st
}

func writeS3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
}

func TestListLevel_DefaultDelimiterAndPagination(t *testing.T) {
	t1 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 17, 11, 0, 0, 0, time.UTC)

	srv := newMockS3Server(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		q := r.URL.Query()
		if q.Get("list-type") != "2" {
			t.Errorf("expected list-type=2, got %v", q)
		}
		w.Header().Set("Content-Type", "application/xml")
		if q.Get("continuation-token") == "" {
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>test-bucket</Name>
  <Prefix>%s</Prefix>
  <Delimiter>%s</Delimiter>
  <IsTruncated>true</IsTruncated>
  <NextContinuationToken>tok-2</NextContinuationToken>
  <Contents>
    <Key>db-1/a.csv</Key>
    <LastModified>%s</LastModified>
    <ETag>"etag-a"</ETag>
    <Size>12</Size>
  </Contents>
  <CommonPrefixes>
    <Prefix>db-1/sub1/</Prefix>
  </CommonPrefixes>
</ListBucketResult>`, q.Get("prefix"), q.Get("delimiter"), t1.Format(time.RFC3339))
			return
		}
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>test-bucket</Name>
  <Prefix>%s</Prefix>
  <Delimiter>%s</Delimiter>
  <IsTruncated>false</IsTruncated>
  <Contents>
    <Key>db-1/b.csv</Key>
    <LastModified>%s</LastModified>
    <ETag>"etag-b"</ETag>
    <Size>34</Size>
  </Contents>
  <CommonPrefixes>
    <Prefix>db-1/sub2/</Prefix>
  </CommonPrefixes>
</ListBucketResult>`, q.Get("prefix"), q.Get("delimiter"), t2.Format(time.RFC3339))
	})

	st := openMockStore(t, srv)
	got, err := st.ListLevel(context.Background(), "db-1/", "")
	if err != nil {
		t.Fatalf("ListLevel: %v", err)
	}

	want := s3.ListResult{
		Objects: []storage.Object{
			{Key: "db-1/a.csv", Size: 12, ETag: `"etag-a"`, Modified: t1},
			{Key: "db-1/b.csv", Size: 34, ETag: `"etag-b"`, Modified: t2},
		},
		Prefixes: []string{"db-1/sub1/", "db-1/sub2/"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListLevel = %+v, want %+v", got, want)
	}

	reqs := srv.requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	if reqs[0].query.Get("delimiter") != "/" {
		t.Errorf("empty delimiter should default to /, got %q", reqs[0].query.Get("delimiter"))
	}
	if reqs[0].query.Get("prefix") != "db-1/" {
		t.Errorf("prefix = %q, want db-1/", reqs[0].query.Get("prefix"))
	}
	if reqs[1].query.Get("continuation-token") != "tok-2" {
		t.Errorf("page 2 continuation-token = %q, want tok-2", reqs[1].query.Get("continuation-token"))
	}
}

func TestMultipartLifecycle(t *testing.T) {
	initiatedAt := time.Date(2026, 12, 17, 12, 30, 0, 0, time.UTC)

	type completeXML struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Parts   []struct {
			PartNumber int32  `xml:"PartNumber"`
			ETag       string `xml:"ETag"`
		} `xml:"Part"`
	}
	var gotComplete completeXML

	srv := newMockS3Server(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<InitiateMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Bucket>test-bucket</Bucket>
  <Key>db-1/data.zip</Key>
  <UploadId>upload-123</UploadId>
</InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut && q.Has("uploadId") && q.Has("partNumber"):
			w.Header().Set("ETag", fmt.Sprintf(`"etag-p%s"`, q.Get("partNumber")))
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && q.Has("uploadId"):
			if err := xml.Unmarshal(body, &gotComplete); err != nil {
				t.Errorf("unmarshal CompleteMultipartUpload: %v", err)
			}
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<CompleteMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Bucket>test-bucket</Bucket>
  <Key>db-1/data.zip</Key>
  <ETag>"final-etag"</ETag>
</CompleteMultipartUploadResult>`)
		case r.Method == http.MethodDelete && q.Has("uploadId"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && q.Has("uploads"):
			w.Header().Set("Content-Type", "application/xml")
			if q.Get("key-marker") == "" {
				_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListMultipartUploadsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Bucket>test-bucket</Bucket>
  <IsTruncated>true</IsTruncated>
  <NextKeyMarker>db-1/first.zip</NextKeyMarker>
  <NextUploadIdMarker>up-1</NextUploadIdMarker>
  <Upload>
    <Key>db-1/first.zip</Key>
    <UploadId>up-1</UploadId>
    <Initiated>%s</Initiated>
  </Upload>
</ListMultipartUploadsResult>`, initiatedAt.Format(time.RFC3339))
				return
			}
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListMultipartUploadsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Bucket>test-bucket</Bucket>
  <IsTruncated>false</IsTruncated>
  <Upload>
    <Key>db-1/second.zip</Key>
    <UploadId>up-2</UploadId>
    <Initiated>%s</Initiated>
  </Upload>
</ListMultipartUploadsResult>`, initiatedAt.Add(time.Minute).Format(time.RFC3339))
		default:
			t.Errorf("unexpected request %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	st := openMockStore(t, srv)
	ctx := context.Background()

	uploadID, err := st.InitiateMultipartUpload(ctx, "db-1/data.zip", "application/zip")
	if err != nil {
		t.Fatalf("InitiateMultipartUpload: %v", err)
	}
	if uploadID != "upload-123" {
		t.Fatalf("uploadID = %q, want upload-123", uploadID)
	}

	etag1, err := st.UploadPart(ctx, "db-1/data.zip", uploadID, 1, bytes.NewReader([]byte("part-one")), 8)
	if err != nil {
		t.Fatalf("UploadPart(1): %v", err)
	}
	if etag1 != `"etag-p1"` {
		t.Fatalf("etag1 = %q, want \"etag-p1\"", etag1)
	}

	// Negative size buffers safely so callers can stream unknown-length parts if needed.
	etag2, err := st.UploadPart(ctx, "db-1/data.zip", uploadID, 2, strings.NewReader("part-two"), -1)
	if err != nil {
		t.Fatalf("UploadPart(2): %v", err)
	}
	if etag2 != `"etag-p2"` {
		t.Fatalf("etag2 = %q, want \"etag-p2\"", etag2)
	}

	if err := st.CompleteMultipartUpload(ctx, "db-1/data.zip", uploadID, []s3.CompletedPart{
		{PartNumber: 1, ETag: etag1},
		{PartNumber: 2, ETag: etag2},
	}); err != nil {
		t.Fatalf("CompleteMultipartUpload: %v", err)
	}
	if len(gotComplete.Parts) != 2 || gotComplete.Parts[0].PartNumber != 1 || gotComplete.Parts[1].ETag != `"etag-p2"` {
		t.Fatalf("CompleteMultipartUpload XML parts = %+v", gotComplete.Parts)
	}

	if err := st.AbortMultipartUpload(ctx, "db-1/data.zip", "upload-abort"); err != nil {
		t.Fatalf("AbortMultipartUpload: %v", err)
	}

	uploads, err := st.ListMultipartUploads(ctx)
	if err != nil {
		t.Fatalf("ListMultipartUploads: %v", err)
	}
	wantUploads := []s3.MultipartUpload{
		{Key: "db-1/first.zip", UploadID: "up-1", Initiated: initiatedAt},
		{Key: "db-1/second.zip", UploadID: "up-2", Initiated: initiatedAt.Add(time.Minute)},
	}
	if !reflect.DeepEqual(uploads, wantUploads) {
		t.Fatalf("ListMultipartUploads = %+v, want %+v", uploads, wantUploads)
	}

	reqs := srv.requests()
	if reqs[0].contentType != "application/zip" {
		t.Errorf("InitiateMultipartUpload Content-Type = %q, want application/zip", reqs[0].contentType)
	}
	if string(reqs[1].body) != "part-one" || string(reqs[2].body) != "part-two" {
		t.Errorf("UploadPart bodies = %q, %q", reqs[1].body, reqs[2].body)
	}
	if reqs[4].method != http.MethodDelete || reqs[4].query.Get("uploadId") != "upload-abort" {
		t.Errorf("AbortMultipartUpload req = %+v", reqs[4])
	}
}

func TestErrNotFoundMappingAcrossOperations(t *testing.T) {
	t.Run("not-found backend errors map to storage.ErrNotFound with cause preserved", func(t *testing.T) {
		srv := newMockS3Server(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			q := r.URL.Query()
			switch {
			case r.Method == http.MethodHead:
				w.WriteHeader(http.StatusNotFound)
			case q.Has("uploadId") && (r.Method == http.MethodPut || r.Method == http.MethodPost || r.Method == http.MethodDelete):
				writeS3Error(w, http.StatusNotFound, "NoSuchUpload")
			default:
				writeS3Error(w, http.StatusNotFound, "NoSuchKey")
			}
		})
		st := openMockStore(t, srv)
		ctx := context.Background()

		ops := []struct {
			name string
			fn   func() error
		}{
			{"Stat", func() error { _, err := st.Stat(ctx, "missing"); return err }},
			{"Get", func() error { _, _, err := st.Get(ctx, "missing"); return err }},
			{"GetRange", func() error { _, _, err := st.GetRange(ctx, "missing", 0, 10); return err }},
			{"Put", func() error { return st.Put(ctx, "missing", strings.NewReader("x"), 1, "text/plain") }},
			{"Delete", func() error { return st.Delete(ctx, "missing") }},
			{"Copy", func() error { return st.Copy(ctx, "missing", "dst") }},
			{"List", func() error { _, err := st.List(ctx, "missing/"); return err }},
			{"ListLevel", func() error { _, err := st.ListLevel(ctx, "missing/", "/"); return err }},
			{"InitiateMultipartUpload", func() error { _, err := st.InitiateMultipartUpload(ctx, "missing", ""); return err }},
			{"UploadPart", func() error {
				_, err := st.UploadPart(ctx, "missing", "up-missing", 1, strings.NewReader("x"), 1)
				return err
			}},
			{"CompleteMultipartUpload", func() error {
				return st.CompleteMultipartUpload(ctx, "missing", "up-missing", []s3.CompletedPart{{PartNumber: 1, ETag: "e"}})
			}},
			{"AbortMultipartUpload", func() error { return st.AbortMultipartUpload(ctx, "missing", "up-missing") }},
			{"ListMultipartUploads", func() error { _, err := st.ListMultipartUploads(ctx); return err }},
			{"Check", func() error { return st.Check(ctx) }},
		}

		for _, op := range ops {
			t.Run(op.name, func(t *testing.T) {
				err := op.fn()
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !errors.Is(err, storage.ErrNotFound) {
					t.Fatalf("%s error = %v, want errors.Is(err, storage.ErrNotFound)", op.name, err)
				}
				if !strings.Contains(err.Error(), "s3.") {
					t.Fatalf("%s error = %q, expected wrapped original cause to remain in chain", op.name, err.Error())
				}
			})
		}
	})

	t.Run("non-not-found backend errors are not mapped to storage.ErrNotFound", func(t *testing.T) {
		srv := newMockS3Server(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			writeS3Error(w, http.StatusForbidden, "AccessDenied")
		})
		st := openMockStore(t, srv)
		ctx := context.Background()

		for name, fn := range map[string]func() error{
			"Stat":                    func() error { _, err := st.Stat(ctx, "k"); return err },
			"Put":                     func() error { return st.Put(ctx, "k", strings.NewReader("x"), 1, "text/plain") },
			"Delete":                  func() error { return st.Delete(ctx, "k") },
			"List":                    func() error { _, err := st.List(ctx, "k/"); return err },
			"ListLevel":               func() error { _, err := st.ListLevel(ctx, "k/", "/"); return err },
			"UploadPart":              func() error { _, err := st.UploadPart(ctx, "k", "u", 1, strings.NewReader("x"), 1); return err },
			"CompleteMultipartUpload": func() error { return st.CompleteMultipartUpload(ctx, "k", "u", nil) },
			"AbortMultipartUpload":    func() error { return st.AbortMultipartUpload(ctx, "k", "u") },
			"ListMultipartUploads":    func() error { _, err := st.ListMultipartUploads(ctx); return err },
		} {
			err := fn()
			if err == nil {
				t.Fatalf("%s: expected error, got nil", name)
			}
			if errors.Is(err, storage.ErrNotFound) {
				t.Fatalf("%s: 403 error must NOT map to storage.ErrNotFound: %v", name, err)
			}
		}
	})
}
