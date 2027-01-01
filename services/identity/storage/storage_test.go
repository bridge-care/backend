package storage

import (
	"bytes"
	"mime/multipart"
	"net/textproto"
	"os"
	"path/filepath"
	"testing"
)

func createMockFileHeader(name string, content []byte) *multipart.FileHeader {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
	part, _ := w.CreatePart(h)
	_, _ = part.Write(content)
	_ = w.Close()

	reader := multipart.NewReader(&b, w.Boundary())
	form, _ := reader.ReadForm(int64(b.Len() + 1024))
	return form.File["file"][0]
}

func TestFileStorage(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "bridgecare_storage_test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	storage := NewFileStorage(tmpDir, "/uploads", 1024*1024)

	emptyHeader := createMockFileHeader("empty.pdf", []byte{})
	if _, err := storage.Save(emptyHeader); err != ErrEmptyFile {
		t.Fatalf("expected ErrEmptyFile, got: %v", err)
	}

	invalidHeader := createMockFileHeader("script.sh", []byte("#!/bin/bash\necho hello"))
	if _, err := storage.Save(invalidHeader); err != ErrInvalidFileType {
		t.Fatalf("expected ErrInvalidFileType, got: %v", err)
	}

	pdfMagic := []byte("%PDF-1.5 test content for valid pdf document signature")
	pdfHeader := createMockFileHeader("sample.pdf", pdfMagic)
	uploaded, err := storage.Save(pdfHeader)
	if err != nil {
		t.Fatalf("expected success saving pdf, got: %v", err)
	}

	if filepath.Ext(uploaded.Filename) != ".pdf" {
		t.Fatalf("expected .pdf extension, got: %s", uploaded.Filename)
	}

	if _, err := os.Stat(filepath.Join(tmpDir, uploaded.Filename)); err != nil {
		t.Fatalf("expected uploaded file to exist on disk: %v", err)
	}
}
