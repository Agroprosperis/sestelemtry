-- The alarm «СЕС дає значно менше прогнозу» (ems-spec
-- ems_pv_underperformance_alarm.md), one row per edge site. Mirror of
-- storage.InitPvAlarmSchema, which creates the table idempotently at API
-- startup — apply manually only when running migrations by hand.
CREATE TABLE IF NOT EXISTS pv_alarm_state (
    site_id     text PRIMARY KEY,
    active      boolean NOT NULL DEFAULT false,
    since       timestamptz,
    cleared_at  timestamptz,
    message     text NOT NULL DEFAULT '',
    fact_kw     double precision,
    forecast_kw double precision,
    context     jsonb,
    notified_at timestamptz,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
