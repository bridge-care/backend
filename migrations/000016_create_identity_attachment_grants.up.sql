CREATE TABLE identity_attachment_grants (
    file_id UUID NOT NULL REFERENCES uploaded_files(id) ON DELETE CASCADE,
    consultation_id UUID NOT NULL,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    is_doctor BOOLEAN NOT NULL,
    PRIMARY KEY (file_id, user_id, consultation_id, is_doctor)
);

CREATE INDEX idx_identity_attachment_grants_user ON identity_attachment_grants (user_id);

UPDATE uploaded_files f
SET purpose = CASE WHEN p.str_document_url = '/api/v1/uploads/' || f.id THEN 'STR' ELSE 'SIP' END
FROM healthcare_providers p
WHERE f.purpose NOT IN ('STR', 'SIP') AND p.user_id = f.uploader_id
  AND '/api/v1/uploads/' || f.id IN (p.str_document_url, p.sip_document_url);

INSERT INTO identity_attachment_grants (file_id, consultation_id, user_id, is_doctor)
SELECT f.id, c.id, u.id, p.is_doctor
FROM consultation_messages m
JOIN consultations c ON c.id = m.consultation_id
JOIN uploaded_files f ON '/api/v1/uploads/' || f.id = m.payload->>'file_url'
LEFT JOIN healthcare_providers d ON d.id = c.doctor_id
CROSS JOIN LATERAL (VALUES (c.patient_id, FALSE), (d.user_id, TRUE)) AS p(user_id, is_doctor)
JOIN users u ON u.id = p.user_id
WHERE f.purpose NOT IN ('STR', 'SIP')
ON CONFLICT DO NOTHING;
