package storage

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"

	"github.com/google/uuid"
)

var (
	ErrFileTooLarge     = errors.New("file size exceeds maximum allowed limit")
	ErrInvalidFileType  = errors.New("file type not allowed: must be PDF, JPEG, or PNG")
	ErrEmptyFile        = errors.New("file cannot be empty")
	ErrStorageOperation = errors.New("storage write operation failed")
)

type UploadedFile struct {
	ID        uuid.UUID `json:"id"`
	Filename  string    `json:"filename"`
	MIMEType  string    `json:"mime_type"`
	SizeBytes int64     `json:"size_bytes"`
	URL       string    `json:"url"`
}

type FileStorage struct {
	baseDir string
	maxSize int64
	urlPath string
}

func NewFileStorage(baseDir, urlPath string, maxSize int64) *FileStorage {
	if baseDir == "" {
		baseDir = "/var/data/uploads"
	}
	if urlPath == "" {
		urlPath = "/uploads"
	}
	if maxSize <= 0 {
		maxSize = 5 * 1024 * 1024
	}
	_ = os.MkdirAll(baseDir, 0750)
	return &FileStorage{
		baseDir: baseDir,
		urlPath: urlPath,
		maxSize: maxSize,
	}
}

func (s *FileStorage) Save(fileHeader *multipart.FileHeader) (*UploadedFile, error) {
	if fileHeader == nil || fileHeader.Size == 0 {
		return nil, ErrEmptyFile
	}
	if fileHeader.Size > s.maxSize {
		return nil, ErrFileTooLarge
	}

	src, err := fileHeader.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = src.Close() }()

	headerBytes := make([]byte, 512)
	n, err := src.Read(headerBytes)
	if err != nil && err != io.EOF {
		return nil, err
	}

	detectedMIME := http.DetectContentType(headerBytes[:n])
	var ext string
	switch {
	case strings.HasPrefix(detectedMIME, "application/pdf"):
		ext = ".pdf"
	case strings.HasPrefix(detectedMIME, "image/jpeg"):
		ext = ".jpg"
	case strings.HasPrefix(detectedMIME, "image/png"):
		ext = ".png"
	default:
		return nil, ErrInvalidFileType
	}

	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	fileID := uuid.New()
	targetFilename := fmt.Sprintf("%s%s", fileID.String(), ext)

	root, err := os.OpenRoot(s.baseDir)
	if err != nil {
		return nil, ErrStorageOperation
	}
	defer func() { _ = root.Close() }()

	dst, err := root.Create(targetFilename)
	if err != nil {
		return nil, ErrStorageOperation
	}
	defer func() { _ = dst.Close() }()

	if _, err := io.Copy(dst, src); err != nil {
		return nil, ErrStorageOperation
	}

	return &UploadedFile{
		ID:        fileID,
		Filename:  targetFilename,
		MIMEType:  detectedMIME,
		SizeBytes: fileHeader.Size,
		URL:       fmt.Sprintf("%s/%s", s.urlPath, targetFilename),
	}, nil
}
