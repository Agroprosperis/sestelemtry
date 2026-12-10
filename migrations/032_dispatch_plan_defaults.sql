-- A site's plan limits in force by default: «Обмеження на всі години
-- плану» as a setting of the site (ems_plan_block_client.md §15.2). Mirror
-- of storage.InitDispatchDefaultsSchema, which creates the table
-- idempotently at API startup — apply manually only when running
-- migrations by hand.
CREATE TABLE IF NOT EXISTS dispatch_plan_defaults (
    site_id    text PRIMARY KEY,
    cfg        jsonb NOT NULL,
    updated_by text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);
