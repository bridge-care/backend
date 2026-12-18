package storage

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/bridge-care/backend/internal/platform/response"
)

type Handler struct {
	storage *FileStorage
}

func NewHandler(storage *FileStorage) *Handler {
	return &Handler{storage: storage}
}

func (h *Handler) RegisterRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/api/v1/uploads", func(sub chi.Router) {
		sub.Use(authMiddleware)
		sub.Post("/documents", h.UploadDocument)
	})

	r.Handle("/uploads/*", http.StripPrefix("/uploads/", http.FileServer(http.Dir(h.storage.baseDir))))
}

func (h *Handler) UploadDocument(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, h.storage.maxSize+4096)
	if err := r.ParseMultipartForm(h.storage.maxSize); err != nil {
		response.Error(w, http.StatusBadRequest, "FILE_TOO_LARGE", "Uploaded file exceeds maximum limit of 5MB", nil)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_FILE", "Missing 'file' field in multipart form", nil)
		return
	}
	_ = file.Close()

	uploaded, err := h.storage.Save(header)
	if err != nil {
		switch err {
		case ErrFileTooLarge:
			response.Error(w, http.StatusBadRequest, "FILE_TOO_LARGE", "File size exceeds 5MB limit", nil)
		case ErrInvalidFileType:
			response.Error(w, http.StatusBadRequest, "INVALID_FILE_TYPE", "File must be PDF, JPEG, or PNG format", nil)
		case ErrEmptyFile:
			response.Error(w, http.StatusBadRequest, "EMPTY_FILE", "Uploaded file cannot be empty", nil)
		default:
			response.Error(w, http.StatusInternalServerError, "STORAGE_ERROR", "Failed to save file to disk", nil)
		}
		return
	}

	response.Success(w, http.StatusCreated, "Document uploaded successfully", uploaded)
}
