-- Fills an EMPTY, throwaway database with 20,000 live products for speed
-- measurements (T9.1). Never run it on a database you want to keep:
--   make perf-search
\set ON_ERROR_STOP on
SELECT setseed(0.42);
INSERT INTO accounts (id, role, phone_e164, name, approval)
SELECT gen_random_uuid(), 'SELLER', '+9170000' || lpad(i::text, 5, '0'), 'Seller ' || i, 'APPROVED' FROM generate_series(1, 200) i;
INSERT INTO seller_profiles (account_id, legal_name, store_name, verified_tag)
SELECT id, name, name || ' store', random() < 0.3 FROM accounts WHERE phone_e164 LIKE '+9170000%';

CREATE TEMP TABLE s AS SELECT row_number() OVER () - 1 AS n, account_id FROM seller_profiles;
CREATE TEMP TABLE c AS SELECT row_number() OVER (ORDER BY slug) - 1 AS n, id, name, spec_schema FROM categories WHERE parent_id IS NOT NULL;
CREATE TEMP TABLE p AS
SELECT gen_random_uuid() AS id, i, (SELECT count(*) FROM c) AS cats,
  (ARRAY['Nova','Zen','Aero','Volt','Orbit','Pulse','Lumen','Kite','Astra','Boson','Cobalt','Delta','Ember','Flux','Gamma','Halo','Ion','Jade','Krypton','Lyra'])[1 + floor(random() * 20)] AS brand,
  (ARRAY['Pro','Lite','Max','Mini','Ultra','Air','Plus','Edge','Prime','Neo'])[1 + floor(random() * 10)] AS tier
FROM generate_series(1, 20000) i;
INSERT INTO products (id, seller_id, category_id, slug, name, brand, model, description, is_local, specs, status, rating_avg, rating_count, published_at, created_at)
SELECT p.id, s.account_id, c.id, 'perf-' || p.i, p.brand || ' ' || c.name || ' ' || p.tier || ' ' || p.i, p.brand, 'M' || p.i,
  repeat('A well made product with a long description. ', 10), random() < 0.3,
  (SELECT coalesce(jsonb_object_agg(f ->> 'key', CASE f ->> 'type'
      WHEN 'number' THEN to_jsonb((1 + (p.i * 7 + length(f ->> 'key')) % 64))
      WHEN 'boolean' THEN to_jsonb(p.i % 2 = 0)
      WHEN 'multi' THEN jsonb_build_array(f -> 'options' -> (p.i % jsonb_array_length(f -> 'options')))
      WHEN 'enum' THEN f -> 'options' -> (p.i % jsonb_array_length(f -> 'options'))
      ELSE to_jsonb('text ' || p.i) END), '{}') FROM jsonb_array_elements(c.spec_schema -> 'fields') f),
  'ACTIVE', round((random() * 5)::numeric, 2), floor(random() * 500), now(), now() - random() * interval '300 days'
FROM p JOIN s ON s.n = p.i % 200 JOIN c ON c.n = p.i % p.cats;
INSERT INTO variants (id, product_id, sku, mrp_paise, price_paise, position)
SELECT gen_random_uuid(), p.id, 'SKU-' || v, x.price * 125 / 100, x.price, v
FROM p CROSS JOIN generate_series(1, 2) v CROSS JOIN LATERAL (SELECT (50000 + floor(random() * 8000000) + p.i * 0)::bigint AS price) x;
INSERT INTO inventory_lots (id, variant_id, owner_seller_id, kind, quantity, sold)
SELECT gen_random_uuid(), v.id, pr.seller_id, 'SELLER', q.n, floor(random() * (q.n + 1))
FROM variants v JOIN products pr ON pr.id = v.product_id CROSS JOIN LATERAL (SELECT floor(random() * 100 + length(v.sku) * 0)::int AS n) q;
INSERT INTO uploads (id, owner_id, purpose, storage_key, content_type, bytes, width, height)
SELECT p.id, pr.seller_id, 'PRODUCT_IMAGE', 'products/perf/' || p.i || '.jpg', 'image/jpeg', 1, 1, 1 FROM p JOIN products pr ON pr.id = p.id;
INSERT INTO product_images (product_id, upload_id, position) SELECT id, id, 0 FROM p;
ANALYZE;
SELECT count(*) AS products FROM products;
