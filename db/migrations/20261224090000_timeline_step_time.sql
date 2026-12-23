-- +goose Up
-- Stamps each timeline step with the moment the status changed. now() is when
-- the transaction began, so two courier updates that overlapped could be listed
-- in the wrong order ("Delivered" before "Out for delivery"). The change holds
-- the sub-order's row lock, so clock_timestamp() follows the real order.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_sub_order_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'INSERT' OR NEW.status IS DISTINCT FROM OLD.status THEN
    INSERT INTO sub_order_events (id, sub_order_id, status, actor, note, at)
    VALUES (gen_random_uuid(), NEW.id, NEW.status,
            coalesce(nullif(current_setting('siliconics.actor', true), ''), 'SYSTEM'),
            coalesce(current_setting('siliconics.note', true), ''),
            clock_timestamp());
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_sub_order_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'INSERT' OR NEW.status IS DISTINCT FROM OLD.status THEN
    INSERT INTO sub_order_events (id, sub_order_id, status, actor, note)
    VALUES (gen_random_uuid(), NEW.id, NEW.status,
            coalesce(nullif(current_setting('siliconics.actor', true), ''), 'SYSTEM'),
            coalesce(current_setting('siliconics.note', true), ''));
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd
