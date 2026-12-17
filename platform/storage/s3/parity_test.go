package s3_test

// Parity with the internal S3 client (and its legacy storage/s3 forwarder):
// Store must match the legacy client's requests, parsed results, presigned
// parameters, and not-found classification so services migrating from
// storage/s3 to platform/storage/s3 see identical backend behaviour.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	legacy "github.com/datakaveri/dx-common-go/internal/storage/s3"
	"github.com/datakaveri/dx-common-go/platform/storage"
	"github.com/datakaveri/dx-common-go/platform/storage/s3"
)

func openBothClients(t *testing.T, endpoint, publicEndpoint string) (*legacy.Client, *s3.Store) {
	t.Helper()
	lc, err := legacy.NewClient(legacy.Config{
		Endpoint:        endpoint,
		Region:          "us-east-1",
		AccessKeyID:     "test-key",
		SecretAccessKey: "test-secret",
		Bucket:          "test-bucket",
		ForcePathStyle:  true,
		PublicEndpoint:  publicEndpoint,
	})
	if err != nil {
		t.Fatalf("legacy.NewClient: %v", err)
	}
	st, err := s3.Open(s3.Config{
		Endpoint:        endpoint,
		Region:          "us-east-1",
		AccessKeyID:     "test-key",
		SecretAccessKey: "test-secret",
		Bucket:          "test-bucket",
		ForcePathStyle:  true,
		PublicEndpoint:  publicEndpoint,
	})
	if err != nil {
		t.Fatalf("s3.Open: %v", err)
	}
	return lc, st
}

func TestListLevelAndMultipartParityWithLegacyClient(t *testing.T) {
	modTime := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)

	srv := newMockS3Server(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case r.Method == http.MethodGet && q.Get("list-type") == "2":
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>test-bucket</Name>
  <Prefix>%s</Prefix>
  <Delimiter>%s</Delimiter>
  <IsTruncated>false</IsTruncated>
  <Contents>
    <Key>db-1/report.pdf</Key>
    <LastModified>%s</LastModified>
    <ETag>"etag-pdf"</ETag>
    <Size>2048</Size>
  </Contents>
  <CommonPrefixes>
    <Prefix>db-1/nested/</Prefix>
  </CommonPrefixes>
</ListBucketResult>`, q.Get("prefix"), q.Get("delimiter"), modTime.Format(time.RFC3339))
		case r.Method == http.MethodPost && q.Has("uploads"):
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<InitiateMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Bucket>test-bucket</Bucket>
  <Key>db-1/up.bin</Key>
  <UploadId>up-parity</UploadId>
</InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut && q.Has("uploadId"):
			w.Header().Set("ETag", `"etag-1"`)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && q.Has("uploadId"):
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>
<CompleteMultipartUploadResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Bucket>test-bucket</Bucket>
  <Key>db-1/up.bin</Key>
  <ETag>"etag-final"</ETag>
</CompleteMultipartUploadResult>`)
		case r.Method == http.MethodDelete && q.Has("uploadId"):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && q.Has("uploads"):
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<ListMultipartUploadsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Bucket>test-bucket</Bucket>
  <IsTruncated>false</IsTruncated>
  <Upload>
    <Key>db-1/up.bin</Key>
    <UploadId>up-parity</UploadId>
    <Initiated>%s</Initiated>
  </Upload>
</ListMultipartUploadsResult>`, modTime.Format(time.RFC3339))
		}
	})

	lc, st := openBothClients(t, srv.srv.URL, "http://public.example:9002")
	ctx := context.Background()

	legacyObjs, legacyPrefixes, err := lc.ListLevel(ctx, "db-1/", "")
	if err != nil {
		t.Fatalf("legacy ListLevel: %v", err)
	}
	platList, err := st.ListLevel(ctx, "db-1/", "")
	if err != nil {
		t.Fatalf("platform ListLevel: %v", err)
	}
	if !reflect.DeepEqual(platList.Prefixes, legacyPrefixes) {
		t.Fatalf("ListLevel prefixes = %v, legacy %v", platList.Prefixes, legacyPrefixes)
	}
	if len(platList.Objects) != len(legacyObjs) ||
		platList.Objects[0].Key != legacyObjs[0].Key ||
		platList.Objects[0].Size != legacyObjs[0].Size ||
		platList.Objects[0].ETag != legacyObjs[0].ETag ||
		!platList.Objects[0].Modified.Equal(legacyObjs[0].LastModified) {
		t.Fatalf("ListLevel objects = %+v, legacy %+v", platList.Objects, legacyObjs)
	}

	lid, err := lc.InitiateMultipartUpload(ctx, "db-1/up.bin", "application/octet-stream")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := st.InitiateMultipartUpload(ctx, "db-1/up.bin", "application/octet-stream")
	if err != nil {
		t.Fatal(err)
	}
	if pid != lid {
		t.Fatalf("uploadID = %q, legacy %q", pid, lid)
	}

	letag, err := lc.UploadPart(ctx, "db-1/up.bin", lid, 1, strings.NewReader("abc"), 3)
	if err != nil {
		t.Fatal(err)
	}
	petag, err := st.UploadPart(ctx, "db-1/up.bin", pid, 1, strings.NewReader("abc"), 3)
	if err != nil {
		t.Fatal(err)
	}
	if petag != letag {
		t.Fatalf("UploadPart ETag = %q, legacy %q", petag, letag)
	}

	lu, err := lc.PresignUploadPart(ctx, "db-1/up.bin", lid, 1, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	pu, err := st.PresignUploadPart(ctx, "db-1/up.bin", pid, 1, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	lURL, _ := url.Parse(lu)
	pURL, _ := url.Parse(pu)
	if lURL.Host != pURL.Host || lURL.Path != pURL.Path ||
		lURL.Query().Get("uploadId") != pURL.Query().Get("uploadId") ||
		lURL.Query().Get("partNumber") != pURL.Query().Get("partNumber") ||
		lURL.Query().Get("X-Amz-Expires") != pURL.Query().Get("X-Amz-Expires") {
		t.Fatalf("PresignUploadPart mismatch:\n legacy: %s\n   plat: %s", lu, pu)
	}

	if err := lc.CompleteMultipartUpload(ctx, "db-1/up.bin", lid, []legacy.CompletedPart{{PartNumber: 1, ETag: letag}}); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteMultipartUpload(ctx, "db-1/up.bin", pid, []s3.CompletedPart{{PartNumber: 1, ETag: petag}}); err != nil {
		t.Fatal(err)
	}

	if err := lc.AbortMultipartUpload(ctx, "db-1/up.bin", lid); err != nil {
		t.Fatal(err)
	}
	if err := st.AbortMultipartUpload(ctx, "db-1/up.bin", pid); err != nil {
		t.Fatal(err)
	}

	luploads, err := lc.ListMultipartUploads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	puploads, err := st.ListMultipartUploads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(puploads) != len(luploads) ||
		puploads[0].Key != luploads[0].Key ||
		puploads[0].UploadID != luploads[0].UploadID ||
		!puploads[0].Initiated.Equal(luploads[0].Initiated) {
		t.Fatalf("ListMultipartUploads = %+v, legacy %+v", puploads, luploads)
	}
}

// TestErrNotFoundParityWithLegacyIsNotFound pins that platform/storage/s3
// agrees with legacy.IsNotFound on every backend error class: HeadObject 404,
// GetObject NoSuchKey, multipart NoSuchUpload, and non-not-found 500.
func TestErrNotFoundParityWithLegacyIsNotFound(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		call func(lc *legacy.Client, st *s3.Store) (legacyErr, platErr error)
		want bool
	}{
		{
			name: "HeadObject 404",
			call: func(lc *legacy.Client, st *s3.Store) (error, error) {
				_, le := lc.HeadObject(ctx, "missing")
				_, pe := st.Stat(ctx, "missing")
				return le, pe
			},
			want: true,
		},
		{
			name: "GetObject NoSuchKey",
			call: func(lc *legacy.Client, st *s3.Store) (error, error) {
				_, _, le := lc.GetObject(ctx, "missing")
				_, _, pe := st.Get(ctx, "missing")
				return le, pe
			},
			want: true,
		},
		{
			name: "AbortMultipartUpload NoSuchUpload",
			call: func(lc *legacy.Client, st *s3.Store) (error, error) {
				le := lc.AbortMultipartUpload(ctx, "missing", "up-missing")
				pe := st.AbortMultipartUpload(ctx, "missing", "up-missing")
				return le, pe
			},
			want: true,
		},
		{
			name: "CompleteMultipartUpload NoSuchUpload",
			call: func(lc *legacy.Client, st *s3.Store) (error, error) {
				le := lc.CompleteMultipartUpload(ctx, "missing", "up-missing", []legacy.CompletedPart{{PartNumber: 1, ETag: "e"}})
				pe := st.CompleteMultipartUpload(ctx, "missing", "up-missing", []s3.CompletedPart{{PartNumber: 1, ETag: "e"}})
				return le, pe
			},
			want: true,
		},
		{
			name: "NoSuchBucket 404 is not object NotFound",
			call: func(lc *legacy.Client, st *s3.Store) (error, error) {
				_, _, le := lc.GetObject(ctx, "no-bucket")
				_, _, pe := st.Get(ctx, "no-bucket")
				return le, pe
			},
			want: false,
		},
		{
			name: "AccessDenied 403 is not NotFound",
			call: func(lc *legacy.Client, st *s3.Store) (error, error) {
				_, _, le := lc.GetObject(ctx, "denied")
				_, _, pe := st.Get(ctx, "denied")
				return le, pe
			},
			want: false,
		},
	}

	srv := newMockS3Server(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		q := r.URL.Query()
		switch {
		case strings.HasSuffix(r.URL.Path, "/no-bucket"):
			writeS3Error(w, http.StatusNotFound, "NoSuchBucket")
		case strings.HasSuffix(r.URL.Path, "/denied"):
			writeS3Error(w, http.StatusForbidden, "AccessDenied")
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		case q.Has("uploadId"):
			writeS3Error(w, http.StatusNotFound, "NoSuchUpload")
		default:
			writeS3Error(w, http.StatusNotFound, "NoSuchKey")
		}
	})
	lc, st := openBothClients(t, srv.srv.URL, "")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			le, pe := tc.call(lc, st)
			if gotLegacy := legacy.IsNotFound(le); gotLegacy != tc.want {
				t.Fatalf("legacy.IsNotFound = %v, want %v (err=%v)", gotLegacy, tc.want, le)
			}
			if gotPlat := errors.Is(pe, storage.ErrNotFound); gotPlat != tc.want {
				t.Fatalf("errors.Is(platErr, storage.ErrNotFound) = %v, want %v (err=%v)", gotPlat, tc.want, pe)
			}
		})
	}
}
