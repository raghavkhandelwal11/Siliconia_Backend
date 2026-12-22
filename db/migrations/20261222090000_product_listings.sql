-- +goose Up
-- Read model for listings and search (T9.1, assessment P2): one row per
-- product a shopper may see, with its lowest price, stock, rating, cover and
-- search text already joined.
--
-- How it stays right: triggers on every table it is built from add the product
-- to listing_dirty, in the same transaction as the change. The next search
-- rebuilds those products first (refresh_product_listings). Writers only ever
-- append, so checkouts never wait for each other on a listing row and cannot
-- deadlock on one.
CREATE TABLE product_listings (
  product_id    uuid PRIMARY KEY REFERENCES products (id) ON DELETE CASCADE,
  slug          text NOT NULL,
  name          text NOT NULL,
  brand         text NOT NULL,
  category_id   uuid NOT NULL,
  is_local      boolean NOT NULL,
  verified_tag  boolean NOT NULL,
  rating_avg    float8 NOT NULL,
  rating_count  int NOT NULL,
  created_at    timestamptz NOT NULL,
  price_paise   bigint NOT NULL,
  mrp_paise     bigint NOT NULL,
  available     int NOT NULL,
  sold          int NOT NULL,
  cover         text NOT NULL,
  specs         jsonb NOT NULL,
  doc           tsvector NOT NULL, -- name, model, brand (A) and category names (D)
  search_text   text NOT NULL      -- name, brand and category name, for part-word matches
);
CREATE INDEX ix_listing_category ON product_listings (category_id);
CREATE INDEX ix_listing_doc ON product_listings USING gin (doc);
CREATE INDEX ix_listing_text_trgm ON product_listings USING gin (search_text gin_trgm_ops);
CREATE INDEX ix_listing_name_trgm ON product_listings USING gin (name gin_trgm_ops);

CREATE TABLE listing_dirty (
  id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  product_id uuid NOT NULL
);

-- What the listing row of a visible product should be.
CREATE VIEW product_listing_source AS
SELECT p.id AS product_id, p.slug, p.name, p.brand, p.category_id, p.is_local, sp.verified_tag,
       p.rating_avg::float8 AS rating_avg, p.rating_count, p.created_at, pv.price_paise, pv.mrp_paise,
       st.available, st.sold, coalesce(cov.storage_key, '') AS cover, p.specs,
       setweight(p.search, 'A') || setweight(to_tsvector('english', c.name || ' ' || coalesce(pc.name, '')), 'D') AS doc,
       p.name || ' ' || p.brand || ' ' || c.name AS search_text
FROM products p
JOIN accounts a ON a.id = p.seller_id AND a.status = 'ACTIVE' AND a.approval = 'APPROVED'
JOIN seller_profiles sp ON sp.account_id = p.seller_id
JOIN categories c ON c.id = p.category_id
LEFT JOIN categories pc ON pc.id = c.parent_id
JOIN LATERAL (SELECT v.price_paise, v.mrp_paise FROM variants v WHERE v.product_id = p.id ORDER BY v.price_paise, v.position LIMIT 1) pv ON TRUE
JOIN LATERAL (SELECT coalesce(sum(l.quantity - l.reserved - l.sold), 0)::int AS available, coalesce(sum(l.sold), 0)::int AS sold
              FROM inventory_lots l JOIN variants v ON v.id = l.variant_id WHERE v.product_id = p.id AND l.kind = 'SELLER') st ON TRUE
LEFT JOIN LATERAL (SELECT u.storage_key FROM product_images i JOIN uploads u ON u.id = i.upload_id
                   WHERE i.product_id = p.id ORDER BY i.position LIMIT 1) cov ON TRUE
WHERE p.status = 'ACTIVE';

-- Rebuilds up to max_rows changed products; returns how many changes it took.
-- One caller at a time: others carry on with rows that are a moment old.
-- +goose StatementBegin
CREATE FUNCTION refresh_product_listings(max_rows int DEFAULT 5000) RETURNS int LANGUAGE plpgsql AS $$
DECLARE
  ids   uuid[];
  taken int;
BEGIN
  IF NOT pg_try_advisory_xact_lock(hashtext('product_listings')) THEN
    RETURN 0;
  END IF;
  -- Take the changes first, then read the data in a later statement: a change
  -- committed in between is seen now and still queued for next time.
  WITH d AS (
    DELETE FROM listing_dirty WHERE id IN (SELECT id FROM listing_dirty ORDER BY id LIMIT max_rows) RETURNING product_id
  ) SELECT array_agg(DISTINCT product_id), count(*) INTO ids, taken FROM d;
  IF taken = 0 THEN
    RETURN 0;
  END IF;
  DELETE FROM product_listings l
  WHERE l.product_id = ANY (ids) AND NOT EXISTS (SELECT 1 FROM product_listing_source s WHERE s.product_id = l.product_id);
  INSERT INTO product_listings AS l (product_id, slug, name, brand, category_id, is_local, verified_tag, rating_avg, rating_count,
                                     created_at, price_paise, mrp_paise, available, sold, cover, specs, doc, search_text)
  SELECT product_id, slug, name, brand, category_id, is_local, verified_tag, rating_avg, rating_count,
         created_at, price_paise, mrp_paise, available, sold, cover, specs, doc, search_text
  FROM product_listing_source WHERE product_id = ANY (ids)
  ON CONFLICT (product_id) DO UPDATE SET
    slug = excluded.slug, name = excluded.name, brand = excluded.brand, category_id = excluded.category_id,
    is_local = excluded.is_local, verified_tag = excluded.verified_tag, rating_avg = excluded.rating_avg,
    rating_count = excluded.rating_count, created_at = excluded.created_at, price_paise = excluded.price_paise,
    mrp_paise = excluded.mrp_paise, available = excluded.available, sold = excluded.sold, cover = excluded.cover,
    specs = excluded.specs, doc = excluded.doc, search_text = excluded.search_text
  WHERE l IS DISTINCT FROM excluded;
  RETURN taken;
END;
$$;

-- Marks the changed product. TG_ARGV[0] names the column holding its ID.
CREATE FUNCTION mark_listing_dirty() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP <> 'INSERT' THEN
    INSERT INTO listing_dirty (product_id) VALUES ((to_jsonb(OLD) ->> TG_ARGV[0])::uuid);
  END IF;
  IF TG_OP = 'INSERT' OR (TG_OP = 'UPDATE' AND to_jsonb(NEW) ->> TG_ARGV[0] IS DISTINCT FROM to_jsonb(OLD) ->> TG_ARGV[0]) THEN
    INSERT INTO listing_dirty (product_id) VALUES ((to_jsonb(NEW) ->> TG_ARGV[0])::uuid);
  END IF;
  RETURN NULL;
END;
$$;

CREATE FUNCTION mark_listing_dirty_stock() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO listing_dirty (product_id) SELECT product_id FROM variants WHERE id = coalesce(NEW.variant_id, OLD.variant_id);
  RETURN NULL;
END;
$$;

CREATE FUNCTION mark_listing_dirty_seller() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO listing_dirty (product_id)
  SELECT id FROM products WHERE status = 'ACTIVE' AND seller_id = (to_jsonb(NEW) ->> TG_ARGV[0])::uuid;
  RETURN NULL;
END;
$$;

CREATE FUNCTION mark_listing_dirty_category() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO listing_dirty (product_id)
  SELECT id FROM products WHERE status = 'ACTIVE'
    AND (category_id = NEW.id OR category_id IN (SELECT id FROM categories WHERE parent_id = NEW.id));
  RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER trg_listing_product AFTER INSERT OR UPDATE ON products
  FOR EACH ROW EXECUTE FUNCTION mark_listing_dirty('id');
CREATE TRIGGER trg_listing_variant AFTER INSERT OR UPDATE OR DELETE ON variants
  FOR EACH ROW EXECUTE FUNCTION mark_listing_dirty('product_id');
CREATE TRIGGER trg_listing_image AFTER INSERT OR UPDATE OR DELETE ON product_images
  FOR EACH ROW EXECUTE FUNCTION mark_listing_dirty('product_id');
-- Launch stock (LAUNCH_NORMAL) is not in listings, so a launch-day rush adds nothing here.
CREATE TRIGGER trg_listing_stock_new AFTER INSERT ON inventory_lots
  FOR EACH ROW WHEN (NEW.kind = 'SELLER') EXECUTE FUNCTION mark_listing_dirty_stock();
CREATE TRIGGER trg_listing_stock_change AFTER UPDATE ON inventory_lots
  FOR EACH ROW WHEN (NEW.kind = 'SELLER' AND (NEW.quantity, NEW.reserved, NEW.sold) IS DISTINCT FROM (OLD.quantity, OLD.reserved, OLD.sold))
  EXECUTE FUNCTION mark_listing_dirty_stock();
CREATE TRIGGER trg_listing_stock_gone AFTER DELETE ON inventory_lots
  FOR EACH ROW WHEN (OLD.kind = 'SELLER') EXECUTE FUNCTION mark_listing_dirty_stock();
CREATE TRIGGER trg_listing_account AFTER UPDATE ON accounts
  FOR EACH ROW WHEN (NEW.role = 'SELLER' AND (NEW.status, NEW.approval) IS DISTINCT FROM (OLD.status, OLD.approval))
  EXECUTE FUNCTION mark_listing_dirty_seller('id');
CREATE TRIGGER trg_listing_seller AFTER UPDATE ON seller_profiles
  FOR EACH ROW WHEN (NEW.verified_tag IS DISTINCT FROM OLD.verified_tag)
  EXECUTE FUNCTION mark_listing_dirty_seller('account_id');
CREATE TRIGGER trg_listing_category AFTER UPDATE ON categories
  FOR EACH ROW WHEN ((NEW.name, NEW.parent_id) IS DISTINCT FROM (OLD.name, OLD.parent_id))
  EXECUTE FUNCTION mark_listing_dirty_category();

-- Fill it for the products that exist now.
INSERT INTO listing_dirty (product_id) SELECT id FROM products WHERE status = 'ACTIVE';
SELECT refresh_product_listings(2147483647);

-- +goose Down
DROP TRIGGER trg_listing_category ON categories;
DROP TRIGGER trg_listing_seller ON seller_profiles;
DROP TRIGGER trg_listing_account ON accounts;
DROP TRIGGER trg_listing_stock_gone ON inventory_lots;
DROP TRIGGER trg_listing_stock_change ON inventory_lots;
DROP TRIGGER trg_listing_stock_new ON inventory_lots;
DROP TRIGGER trg_listing_image ON product_images;
DROP TRIGGER trg_listing_variant ON variants;
DROP TRIGGER trg_listing_product ON products;
DROP FUNCTION mark_listing_dirty_category();
DROP FUNCTION mark_listing_dirty_seller();
DROP FUNCTION mark_listing_dirty_stock();
DROP FUNCTION mark_listing_dirty();
DROP FUNCTION refresh_product_listings(int);
DROP VIEW product_listing_source;
DROP TABLE listing_dirty;
DROP TABLE product_listings;
