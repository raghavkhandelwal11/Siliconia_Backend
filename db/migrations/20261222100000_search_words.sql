-- +goose Up
-- The words that appear in listed products (names, brands, categories), used
-- to suggest a spelling when a search finds nothing (T9.2). Words are only
-- added; a suggestion is shown only if searching for it finds products.
CREATE TABLE search_words (
  word text PRIMARY KEY
);

-- +goose StatementBegin
CREATE FUNCTION add_search_words() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO search_words (word)
  SELECT DISTINCT w FROM changed, regexp_split_to_table(lower(search_text), '[^[:alnum:]]+') w
  WHERE length(w) BETWEEN 3 AND 30 AND w !~ '^[0-9]+$'
  ON CONFLICT DO NOTHING;
  RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER trg_search_words_new AFTER INSERT ON product_listings
  REFERENCING NEW TABLE AS changed FOR EACH STATEMENT EXECUTE FUNCTION add_search_words();
CREATE TRIGGER trg_search_words_change AFTER UPDATE ON product_listings
  REFERENCING NEW TABLE AS changed FOR EACH STATEMENT EXECUTE FUNCTION add_search_words();

INSERT INTO search_words (word)
SELECT DISTINCT w FROM product_listings, regexp_split_to_table(lower(search_text), '[^[:alnum:]]+') w
WHERE length(w) BETWEEN 3 AND 30 AND w !~ '^[0-9]+$';

-- +goose Down
DROP TRIGGER trg_search_words_change ON product_listings;
DROP TRIGGER trg_search_words_new ON product_listings;
DROP FUNCTION add_search_words();
DROP TABLE search_words;
