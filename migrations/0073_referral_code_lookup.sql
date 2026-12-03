-- Keep lookup data derived from the existing private JSON. No extension or
-- second mutable inventory is required; old records are indexed on upgrade.
CREATE FUNCTION np_referral_code_hashes(document jsonb) RETURNS text[]
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $$
    SELECT COALESCE(pg_catalog.array_agg(
        pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to(code->>'code', 'UTF8')), 'hex')
    ), ARRAY[]::text[])
    FROM pg_catalog.jsonb_array_elements(
        CASE WHEN pg_catalog.jsonb_typeof(document->'codes') = 'array'
             THEN document->'codes' ELSE '[]'::jsonb END
    ) AS entries(code)
    WHERE pg_catalog.jsonb_typeof(code->'code') = 'string'
$$;

CREATE INDEX np_users_referral_codes_idx ON np_users
USING gin (np_referral_code_hashes(referral));
