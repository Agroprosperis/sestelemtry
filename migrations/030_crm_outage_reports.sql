-- Daily grid-outage reports to the Agroprosperis CRM. Mirror of
-- storage.InitCrmOutageSchema, which creates these tables idempotently at
-- API startup — apply manually only when running migrations by hand.

-- The integration's switch and address, edited on the «Звіти відключень
-- у CRM» page: one row. Off until an administrator switches it on.
CREATE TABLE IF NOT EXISTS crm_outage_settings (
    id         smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    enabled    boolean NOT NULL DEFAULT false,
    url        text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- A site's CRM passport: the legal entity it reports for and its sender
-- id (the CRM takes any string up to 100 characters). A cleared field
-- stays as an empty string, so the seed below never brings an edited value
-- back.
CREATE TABLE IF NOT EXISTS crm_outage_sites (
    organization_id text PRIMARY KEY,
    edrpou          text NOT NULL DEFAULT '',
    sender_id       text NOT NULL DEFAULT '',
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- One report per site and Kyiv civil day, with the exact body that went
-- out. status: sent | failed | rejected | no_data. attempted_at is the
-- last POST, checked_at the last time the day was computed, sent_at the
-- last time the CRM took it.
CREATE TABLE IF NOT EXISTS crm_outage_reports (
    organization_id text NOT NULL,
    report_date     date NOT NULL,
    status          text NOT NULL,
    event_count     integer NOT NULL DEFAULT 0,
    coverage_pct    double precision NOT NULL DEFAULT 0,
    http_status     integer NOT NULL DEFAULT 0,
    error_code      text NOT NULL DEFAULT '',
    error_message   text NOT NULL DEFAULT '',
    payload         jsonb,
    checked_at      timestamptz NOT NULL DEFAULT now(),
    attempted_at    timestamptz,
    sent_at         timestamptz,
    PRIMARY KEY (organization_id, report_date)
);

-- The known elevators. sender_id names this system and the site.
-- Дубовʼязівський is one legal entity with two sites.
INSERT INTO crm_outage_sites (organization_id, edrpou, sender_id) VALUES
    ('ab',  '35599189', 'sestelemetry-ab'),
    ('ze',  '38328468', 'sestelemetry-ze'),
    ('ke',  '36744485', 'sestelemetry-ke'),
    ('pe',  '35882888', 'sestelemetry-pe'),
    ('pde', '35291996', 'sestelemetry-pde'),
    ('sm',  '34709632', 'sestelemetry-sm'),
    ('de',  '34072570', 'sestelemetry-de'),
    ('de1', '34072570', 'sestelemetry-de1')
ON CONFLICT (organization_id) DO NOTHING;
