CREATE TABLE feishu_outbox (
  alert_id INTEGER PRIMARY KEY REFERENCES webhook_alerts(id),
  attempts INTEGER NOT NULL DEFAULT 0,
  available_at_ms INTEGER NOT NULL DEFAULT 0,
  sent_at_ms INTEGER
);
CREATE INDEX feishu_outbox_ready ON feishu_outbox(available_at_ms,alert_id)
  WHERE sent_at_ms IS NULL AND attempts < 5;
