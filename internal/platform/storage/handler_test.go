package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/middleware"
	"github.com/bridge-care/backend/internal/testutil"
)

func withSubject(next http.Handler, userID, role string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), middleware.UserContextKey, &middleware.UserClaims{
			UserID: userID,
			Role:   role,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func TestStorageHandlerProtectedUploadAndServe(t *testing.T) {
	env := testutil.SetupTestEnv(t)
	if err := database.SeedAll(context.Background(), env.PGPool); err != nil {
		t.Fatalf("seed db error: %v", err)
	}

	tmpDir, err := os.MkdirTemp("", "bridgecare_upload_handler")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	fs := NewFileStorage(tmpDir, "/api/v1/uploads", 1024*1024)
	repo := NewRepository(env.PGPool)
	h := NewHandler(fs, repo)

	ownerID := "60000000-0000-0000-0000-000000000006"
	adminID := "10000000-0000-0000-0000-000000000001"
	dispatcherID := "55000000-0000-0000-0000-000000000055"
	strangerID := "30000000-0000-0000-0000-000000000003"

	makeRouter := func(uid, role string) *chi.Mux {
		r := chi.NewRouter()
		h.RegisterRoutes(r, func(next http.Handler) http.Handler {
			return withSubject(next, uid, role)
		})
		return r
	}

	ownerRouter := makeRouter(ownerID, "PATIENT")
	pubReq := httptest.NewRequest(http.MethodGet, "/uploads/", nil)
	pubRec := httptest.NewRecorder()
	ownerRouter.ServeHTTP(pubRec, pubReq)
	if pubRec.Code != http.StatusNotFound {
		t.Fatalf("expected public /uploads/ removed (404), got %d", pubRec.Code)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, _ := mw.CreateFormFile("file", "str.pdf")
	_, _ = part.Write([]byte("%PDF-1.7 document payload for protected upload test"))
	_ = mw.Close()

	dispReq := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/documents", bytes.NewReader(body.Bytes()))
	dispReq.Header.Set("Content-Type", mw.FormDataContentType())
	dispRec := httptest.NewRecorder()
	makeRouter(dispatcherID, "DISPATCHER").ServeHTTP(dispRec, dispReq)
	if dispRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for DISPATCHER uploading documents, got %d", dispRec.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/uploads/documents", bytes.NewReader(body.Bytes()))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	ownerRouter.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 upload, got %d body=%s", rec.Code, rec.Body.String())
	}
	var uploadEnv struct {
		Data UploadedFile `json:"data"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&uploadEnv); err != nil {
		t.Fatalf("decode upload resp: %v", err)
	}
	if !strings.HasPrefix(uploadEnv.Data.URL, "/api/v1/uploads/") {
		t.Fatalf("expected protected URL prefix, got %s", uploadEnv.Data.URL)
	}

	getOwner := httptest.NewRecorder()
	ownerRouter.ServeHTTP(getOwner, httptest.NewRequest(http.MethodGet, uploadEnv.Data.URL, nil))
	if getOwner.Code != http.StatusOK {
		t.Fatalf("expected 200 owner download, got %d", getOwner.Code)
	}
	if getOwner.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(getOwner.Header().Get("Content-Security-Policy"), "sandbox") ||
		!strings.Contains(getOwner.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("missing isolation headers on PDF serve: %+v", getOwner.Header())
	}

	getAdmin := httptest.NewRecorder()
	makeRouter(adminID, "ADMIN").ServeHTTP(getAdmin, httptest.NewRequest(http.MethodGet, uploadEnv.Data.URL, nil))
	if getAdmin.Code != http.StatusOK {
		t.Fatalf("expected 200 admin download, got %d", getAdmin.Code)
	}

	getStranger := httptest.NewRecorder()
	makeRouter(strangerID, "NURSE").ServeHTTP(getStranger, httptest.NewRequest(http.MethodGet, uploadEnv.Data.URL, nil))
	if getStranger.Code != http.StatusForbidden {
		t.Fatalf("expected 403 stranger download, got %d", getStranger.Code)
	}

	getMissing := httptest.NewRecorder()
	ownerRouter.ServeHTTP(getMissing, httptest.NewRequest(http.MethodGet, "/api/v1/uploads/"+uuid.NewString(), nil))
	if getMissing.Code != http.StatusNotFound {
		t.Fatalf("expected 404 missing file, got %d", getMissing.Code)
	}

	if _, err := fs.OpenFile("../escape.pdf"); err == nil {
		t.Fatalf("expected OpenFile to reject path traversal")
	}
}
