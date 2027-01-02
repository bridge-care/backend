ALTER TABLE provider_services
    ADD CONSTRAINT fk_provider_services_provider FOREIGN KEY (provider_id) REFERENCES healthcare_providers(id) ON DELETE CASCADE NOT VALID;
ALTER TABLE home_care_bookings
    ADD CONSTRAINT fk_bookings_patient FOREIGN KEY (patient_id) REFERENCES users(id) NOT VALID,
    ADD CONSTRAINT fk_bookings_provider FOREIGN KEY (healthcare_provider_id) REFERENCES healthcare_providers(id) NOT VALID;
ALTER TABLE home_care_action_summaries
    ADD CONSTRAINT fk_action_summaries_provider FOREIGN KEY (healthcare_provider_id) REFERENCES healthcare_providers(id) NOT VALID;
ALTER TABLE consultations
    ADD CONSTRAINT fk_consultations_patient FOREIGN KEY (patient_id) REFERENCES users(id) NOT VALID,
    ADD CONSTRAINT fk_consultations_doctor FOREIGN KEY (doctor_id) REFERENCES healthcare_providers(id) NOT VALID;
ALTER TABLE consultation_messages
    ADD CONSTRAINT fk_messages_sender FOREIGN KEY (sender_id) REFERENCES users(id) NOT VALID;
ALTER TABLE doctor_schedules
    ADD CONSTRAINT fk_doctor_schedules_doctor FOREIGN KEY (doctor_id) REFERENCES healthcare_providers(id) ON DELETE CASCADE NOT VALID;
ALTER TABLE ambulance_fleets
    ADD CONSTRAINT fk_ambulance_driver FOREIGN KEY (driver_id) REFERENCES users(id) NOT VALID;
ALTER TABLE ambulance_requests
    ADD CONSTRAINT fk_requests_patient FOREIGN KEY (patient_id) REFERENCES users(id) NOT VALID;
ALTER TABLE payments
    ADD CONSTRAINT fk_payments_booking FOREIGN KEY (booking_id) REFERENCES home_care_bookings(id) NOT VALID,
    ADD CONSTRAINT fk_payments_consultation FOREIGN KEY (consultation_id) REFERENCES consultations(id) NOT VALID,
    ADD CONSTRAINT fk_payments_ambulance FOREIGN KEY (ambulance_request_id) REFERENCES ambulance_requests(id) NOT VALID;
ALTER TABLE audit_logs
    ADD CONSTRAINT audit_logs_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL NOT VALID;
ALTER TABLE device_tokens
    ADD CONSTRAINT device_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE NOT VALID;
ALTER TABLE notification_logs
    ADD CONSTRAINT notification_logs_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL NOT VALID;
