-- +goose Up
-- T10.5: feature switches, changed in Admin settings.
INSERT INTO config (key, value) VALUES
  ('features.recommendations', '{"mode": "on"}'),
  ('features.creator_applications', '{"mode": "on"}'),
  ('features.promoter_applications', '{"mode": "on"}')
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DELETE FROM config WHERE key LIKE 'features.%';
