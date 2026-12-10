-- A user's choices of how a screen looks, by site: the plan chart's
-- hidden lines (ems_plan_block_client.md §15.1 п.5). Mirror of
-- storage.InitViewPrefsSchema, which creates the table idempotently at API
-- startup — apply manually only when running migrations by hand.
CREATE TABLE IF NOT EXISTS user_view_prefs (
    user_email text NOT NULL,
    site_id    text NOT NULL,
    view       text NOT NULL,
    value      jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_email, site_id, view)
);
