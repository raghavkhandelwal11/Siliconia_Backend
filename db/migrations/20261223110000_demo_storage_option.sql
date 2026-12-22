-- +goose Up
-- T10.7: the demo phone had its storage size inside the colour, so the colour
-- picker offered "Silver 512 GB". Storage is an option of its own.
UPDATE variants v SET attrs = '{"Colour": "Silver", "Storage": "256 GB"}'
FROM products p JOIN seller_profiles s ON s.account_id = p.seller_id AND s.is_platform
WHERE p.id = v.product_id AND v.sku = 'ZENPRO-12-256-SLV' AND v.attrs = '{"Colour": "Silver"}';
UPDATE variants v SET attrs = '{"Colour": "Silver", "Storage": "512 GB"}'
FROM products p JOIN seller_profiles s ON s.account_id = p.seller_id AND s.is_platform
WHERE p.id = v.product_id AND v.sku = 'ZENPRO-12-512-SLV' AND v.attrs = '{"Colour": "Silver 512 GB"}';

-- +goose Down
SELECT 1;
