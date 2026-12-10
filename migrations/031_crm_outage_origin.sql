-- The Origin header for the CRM outage reports: the CRM's gateway refuses
-- a request without one ("Origin cannot be null") and one outside its
-- allow-list ("Invalid CORS request"). Empty sends none. Mirror of
-- storage.InitCrmOutageSchema, which runs this idempotently at API
-- startup — apply manually only when running migrations by hand.
ALTER TABLE crm_outage_settings ADD COLUMN IF NOT EXISTS origin text NOT NULL DEFAULT '';
