package storage

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/authz"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/platform/response"
)

const multipartMemoryLimit = 1 << 20

type Handler struct {
	storage *FileStorage
	repo    *Repository
}

func NewHandler(storage *FileStorage, repo *Repository) *Handler {
	return &Handler{storage: storage, repo: repo}
}

func (h *Handler) RegisterRoutes(r chi.Router, authMiddleware func(http.Handler) http.Handler) {
	r.Route("/api/v1/uploads", func(sub chi.Router) {
		sub.Use(authMiddleware)
		sub.Post("/documents", h.UploadDocument)
		sub.Get("/{id}", h.ServeDocument)
	})
}

func (h *Handler) UploadDocument(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromClaims(w, r)
	if !ok {
		return
	}
	if !authz.HasPermission(sub.Role, authz.PermissionDocumentUpload) {
		response.Error(w, http.StatusForbidden, "FORBIDDEN", "Access denied for document upload", nil)
		return
	}
	if h.repo == nil {
		response.Error(w, http.StatusInternalServerError, "STORAGE_ERROR", "File metadata repository is not configured", nil)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, h.storage.maxSize+4096)
	if err := r.ParseMultipartForm(multipartMemoryLimit); err != nil {
		response.Error(w, http.StatusBadRequest, "FILE_TOO_LARGE", "Uploaded file exceeds maximum limit of 5MB", nil)
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	file, header, err := r.FormFile("file")
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_FILE", "Missing 'file' field in multipart form", nil)
		return
	}
	_ = file.Close()

	uploaded, err := h.storage.Save(header)
	if err != nil {
		writeStorageError(w, err)
		return
	}

	purpose := normalizePurpose(r.FormValue("purpose"))
	meta := &FileMetadata{
		ID:             uploaded.ID,
		UploaderID:     sub.UserID,
		StoredFilename: uploaded.Filename,
		MIMEType:       uploaded.MIMEType,
		SizeBytes:      uploaded.SizeBytes,
		Purpose:        purpose,
		CreatedAt:      time.Now().UTC(),
	}
	if err := h.repo.InsertFile(r.Context(), meta); err != nil {
		_ = h.storage.DeleteFile(uploaded.Filename)
		response.Error(w, http.StatusInternalServerError, "STORAGE_ERROR", "Failed to persist uploaded file metadata", nil)
		return
	}

	response.Success(w, http.StatusCreated, "Document uploaded successfully", uploaded)
}

func (h *Handler) ServeDocument(w http.ResponseWriter, r *http.Request) {
	sub, ok := subjectFromClaims(w, r)
	if !ok {
		return
	}
	if h.repo == nil {
		response.Error(w, http.StatusInternalServerError, "STORAGE_ERROR", "File metadata repository is not configured", nil)
		return
	}
	fileID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_FILE_ID", "Invalid file identifier format", nil)
		return
	}

	meta, err := h.repo.GetFileForAuthorizedUser(r.Context(), fileID, sub)
	if err != nil {
		switch {
		case errors.Is(err, ErrFileNotFound):
			response.Error(w, http.StatusNotFound, "FILE_NOT_FOUND", "File not found", nil)
		case errors.Is(err, ErrFileForbidden):
			response.Error(w, http.StatusForbidden, "FORBIDDEN", "Access denied for this file", nil)
		default:
			response.Error(w, http.StatusInternalServerError, "STORAGE_ERROR", "Failed to resolve file metadata", nil)
		}
		return
	}

	f, err := h.storage.OpenFile(meta.StoredFilename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			response.Error(w, http.StatusNotFound, "FILE_NOT_FOUND", "Stored file not found", nil)
			return
		}
		response.Error(w, http.StatusInternalServerError, "STORAGE_ERROR", "Failed to read stored file", nil)
		return
	}
	defer func() { _ = f.Close() }()

	disposition := "attachment"
	if strings.HasPrefix(meta.MIMEType, "image/jpeg") || strings.HasPrefix(meta.MIMEType, "image/png") {
		disposition = "inline"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", meta.MIMEType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, meta.StoredFilename))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func subjectFromClaims(w http.ResponseWriter, r *http.Request) (authz.Subject, bool) {
	claims, ok := middleware.GetUserClaims(r.Context())
	if !ok {
		response.Error(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing user authentication", nil)
		return authz.Subject{}, false
	}
	userID, err := uuid.Parse(claims.UserID)
	if err != nil {
		response.Error(w, http.StatusBadRequest, "INVALID_USER_ID", "Invalid user ID format", nil)
		return authz.Subject{}, false
	}
	var providerID *uuid.UUID
	if claims.ProviderID != nil {
		if parsed, parseErr := uuid.Parse(*claims.ProviderID); parseErr == nil {
			providerID = &parsed
		}
	}
	return authz.Subject{
		UserID:     userID,
		ProviderID: providerID,
		Role:       claims.Role,
		IsVerified: claims.IsVerified,
	}, true
}

func normalizePurpose(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "STR", "SIP", "CONSULTATION_ATTACHMENT":
		return strings.ToUpper(strings.TrimSpace(raw))
	default:
		return "GENERAL"
	}
}

func writeStorageError(w http.ResponseWriter, err error) {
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
}
