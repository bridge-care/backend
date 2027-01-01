DROP TABLE dead_events, inbox, outbox;
DROP TABLE ledger_opening_balance, payment_orders, financial_ledger_entries, payment_webhook_events, payments;
DROP FUNCTION update_timestamp_column();
DROP TYPE ledger_entry_type_enum, payment_gateway_status_enum;
