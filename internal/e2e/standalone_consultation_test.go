package e2e_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/bridge-care/backend/services/consultation"
	"github.com/bridge-care/backend/services/identity/storage"
)

const standalonePDF = "%PDF-1.4\n%%EOF\n"

func (f standaloneFixture) verifyConsultation(t *testing.T) {
	url := f.urls["consultation"]
	doctor := *f.doctor.User.ProviderID
	day := int(time.Now().In(time.FixedZone("Asia/Jakarta", 7*3600)).Weekday())
	schedule := consultation.UpsertDoctorSchedulesRequest{Schedules: []consultation.UpsertScheduleItem{{DayOfWeek: day, StartTime: "00:00", EndTime: "23:59", MaxQuota: 5, IsActive: true}}}
	expectResponse(t, http.MethodPut, url+"/api/v1/doctors/me/schedules", f.doctor.AccessToken, "", schedule, http.StatusOK)
	payload := consultation.CreateConsultationRequest{DoctorID: doctor}
	order := decodeResponseData[consultation.CreateConsultationResponse](t, expectResponse(t, http.MethodPost, url+"/api/v1/consultations", f.patient.AccessToken, uuid.NewString(), payload, http.StatusCreated))
	id := order.ConsultationID
	path := "/api/v1/consultations/" + id.String()
	f.settleOrder(t, order.PaymentDetails.OrderID, order.Price)
	f.waitProjection(t, "consultation", `SELECT EXISTS (SELECT 1 FROM consultations WHERE id=$1 AND patient_id=$2 AND doctor_id=$3 AND status='PAID_WAITING_DOCTOR')`, id, f.patient.User.ID, doctor)
	patient := f.connectConsultation(t, path, f.patient.AccessToken)
	peer := f.connectConsultation(t, path, f.doctor.AccessToken)
	waitForE2EWSEvent(t, patient, "SESSION_ENGAGED")
	f.shareConsultationFile(t, patient, peer, f.patient.AccessToken, f.doctor.AccessToken, "CONSULTATION_ATTACHMENT", http.StatusOK)
	f.shareConsultationFile(t, peer, patient, f.doctor.AccessToken, f.patient.AccessToken, "STR", http.StatusForbidden)
	f.shareConsultationFile(t, peer, patient, f.doctor.AccessToken, f.patient.AccessToken, "SIP", http.StatusForbidden)
	expectResponse(t, http.MethodPost, url+path+"/end", f.patient.AccessToken, "", nil, http.StatusForbidden)
	expectResponse(t, http.MethodPost, url+path+"/end", f.doctor.AccessToken, "", nil, http.StatusOK)
	expectResponse(t, http.MethodPost, url+path+"/summary", f.doctor.AccessToken, "", consultation.FileSummaryRequest{MedicalSummary: "Synthetic consultation summary."}, http.StatusOK)
	f.waitProjection(t, "reporting", `SELECT EXISTS (SELECT 1 FROM reporting_orders WHERE order_ref=$1 AND order_type='CONSULTATION' AND status='SUMMARY_FILED')`, id)
	f.checkNotifications(t, id, "SUMMARY_FILED")
}

func (f standaloneFixture) connectConsultation(t *testing.T, path, bearer string) *websocket.Conn {
	t.Helper()
	url := f.urls["consultation"]
	ticket := decodeResponseData[consultation.WSTicketResponse](t, expectResponse(t, http.MethodPost, url+path+"/ws-ticket", bearer, "", nil, http.StatusOK))
	header := http.Header{"Origin": []string{"http://127.0.0.1:28481"}}
	conn, res, err := websocket.DefaultDialer.DialContext(t.Context(), "ws"+strings.TrimPrefix(url, "http")+"/ws/consultations?ticket="+ticket.Ticket, header)
	if err != nil {
		if res != nil {
			_ = res.Body.Close()
		}
		t.Fatalf("open consultation WebSocket: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func (f standaloneFixture) shareConsultationFile(t *testing.T, sender, peer *websocket.Conn, senderToken, peerToken, purpose string, want int) {
	t.Helper()
	url := f.uploadConsultationFile(t, senderToken, purpose)
	if err := sender.WriteJSON(consultation.WSMessage{Event: "SEND_MESSAGE", Data: map[string]any{"message_type": "DOCUMENT", "file_url": url}}); err != nil {
		t.Fatal(err)
	}
	for _, conn := range []*websocket.Conn{sender, peer} {
		_, frame := waitForE2EChatJSON(t, conn)
		if !bytes.Contains(frame.Data, []byte(url)) {
			t.Fatalf("wrong uploaded file in chat: %s", frame.Data)
		}
	}
	download := f.urls["identity"] + url
	body := expectResponse(t, http.MethodGet, download, peerToken, "", nil, want)
	if want == http.StatusOK && string(body) != standalonePDF {
		t.Fatal("download changed the uploaded bytes")
	}
	expectResponse(t, http.MethodGet, download, f.other.AccessToken, "", nil, http.StatusForbidden)
}

func (f standaloneFixture) uploadConsultationFile(t *testing.T, bearer, purpose string) string {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, err := writer.CreateFormFile("file", "consultation.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(file, standalonePDF); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("purpose", purpose); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.urls["identity"]+"/api/v1/uploads/documents", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	res, err := fixtureHTTPClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusCreated {
		t.Fatalf("upload returned %d: %s: %v", res.StatusCode, data, err)
	}
	return decodeResponseData[storage.UploadedFile](t, data).URL
}
