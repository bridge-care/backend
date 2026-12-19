package storage

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestStorageHandlerUploadAndServe(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "bridgecare_upload_handler")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	fs := NewFileStorage(tmpDir, "/uploads", 1024*1024)
	r := chi.NewRouter()
	NewHandler(fs).RegisterRoutes(r, func(next http.Handler) http.Handler { return next })

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, _ := mw.CreateFormFile("file", "str.pdf")
	_, _ = part.Write([]byte("%PDF-1.7 document payload for upload handler test"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/documents", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 upload, got %d body=%s", rec.Code, rec.Body.String())
	}

	reqMissing := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/documents", &bytes.Buffer{})
	reqMissing.Header.Set("Content-Type", "multipart/form-data; boundary=abc")
	recMissing := httptest.NewRecorder()
	r.ServeHTTP(recMissing, reqMissing)
	if recMissing.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid multipart, got %d", recMissing.Code)
	}

	var emptyFieldBody bytes.Buffer
	mw2 := multipart.NewWriter(&emptyFieldBody)
	p2, _ := mw2.CreateFormFile("file", "empty.pdf")
	_, _ = p2.Write([]byte{})
	_ = mw2.Close()
	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/documents", &emptyFieldBody)
	reqEmpty.Header.Set("Content-Type", mw2.FormDataContentType())
	recEmpty := httptest.NewRecorder()
	r.ServeHTTP(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 empty upload, got %d", recEmpty.Code)
	}

	var badTypeBody bytes.Buffer
	mw3 := multipart.NewWriter(&badTypeBody)
	p3, _ := mw3.CreateFormFile("file", "bad.sh")
	_, _ = p3.Write([]byte("#!/bin/sh\necho bad"))
	_ = mw3.Close()
	reqBadType := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/documents", &badTypeBody)
	reqBadType.Header.Set("Content-Type", mw3.FormDataContentType())
	recBadType := httptest.NewRecorder()
	r.ServeHTTP(recBadType, reqBadType)
	if recBadType.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid file type, got %d", recBadType.Code)
	}

	var noFieldBody bytes.Buffer
	mw4 := multipart.NewWriter(&noFieldBody)
	p4, _ := mw4.CreateFormFile("other", "doc.pdf")
	_, _ = p4.Write([]byte("%PDF-1.7"))
	_ = mw4.Close()
	reqNoField := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/documents", &noFieldBody)
	reqNoField.Header.Set("Content-Type", mw4.FormDataContentType())
	recNoField := httptest.NewRecorder()
	r.ServeHTTP(recNoField, reqNoField)
	if recNoField.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 missing file field, got %d", recNoField.Code)
	}

	tinyFS := NewFileStorage(tmpDir, "", 0)
	tinyRouter := chi.NewRouter()
	NewHandler(tinyFS).RegisterRoutes(tinyRouter, func(next http.Handler) http.Handler { return next })
	smallFS := NewFileStorage(tmpDir, "/uploads", 8)
	var bigBody bytes.Buffer
	mw5 := multipart.NewWriter(&bigBody)
	p5, _ := mw5.CreateFormFile("file", "big.pdf")
	_, _ = p5.Write([]byte("%PDF-1.7 too large payload exceeding 8 bytes"))
	_ = mw5.Close()
	smallRouter := chi.NewRouter()
	NewHandler(smallFS).RegisterRoutes(smallRouter, func(next http.Handler) http.Handler { return next })
	reqBig := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/documents", &bigBody)
	reqBig.Header.Set("Content-Type", mw5.FormDataContentType())
	recBig := httptest.NewRecorder()
	smallRouter.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 too large payload, got %d", recBig.Code)
	}
}
