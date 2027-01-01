DROP TRIGGER ambulance_fleet_changed ON ambulance_fleets;
DROP FUNCTION append_fleet_changed();
DROP TABLE notification_push_receipts, notification_deliveries, notification_orders, notification_users, reporting_ledger, reporting_fleets, reporting_providers, reporting_orders;
ALTER TABLE audit_logs DROP COLUMN event_id;
ALTER TABLE ambulance_requests DROP COLUMN billing_audited;
