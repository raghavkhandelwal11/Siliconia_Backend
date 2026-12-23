-- +goose Up
-- Refreshes the statistics of the search table and folds its new rows into
-- the text indexes. Search calls it after rebuilding many products at once;
-- otherwise searches stay slow until autovacuum gets there (assessment v2,
-- N1). Only the owner may ANALYZE a table, so it runs as the owner; it takes
-- no input and changes no data.
-- +goose StatementBegin
CREATE FUNCTION tune_product_listings() RETURNS void LANGUAGE plpgsql
SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  PERFORM gin_clean_pending_list('public.ix_listing_doc'::regclass);
  PERFORM gin_clean_pending_list('public.ix_listing_text_trgm'::regclass);
  PERFORM gin_clean_pending_list('public.ix_listing_name_trgm'::regclass);
  ANALYZE public.product_listings;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION tune_product_listings() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION tune_product_listings() TO siliconia_app;

-- +goose Down
DROP FUNCTION tune_product_listings();
