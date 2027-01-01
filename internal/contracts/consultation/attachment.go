package consultation

import "github.com/google/uuid"

const AttachmentShared = "attachment_shared"

type Attachment struct {
	FileID         uuid.UUID  `json:"file_id"`
	ConsultationID uuid.UUID  `json:"consultation_id"`
	PatientUserID  uuid.UUID  `json:"patient_user_id"`
	DoctorUserID   *uuid.UUID `json:"doctor_user_id"`
}
