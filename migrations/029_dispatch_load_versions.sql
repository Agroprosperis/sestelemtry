-- The expected load on its own, apart from the plan's actions
-- (ems-spec ems_plan_block_client.md §5): every save is a new version;
-- the first one takes the loads of the plan in force. Mirror of
-- storage.InitEdgeSchema (dispatchLoadSchema), which runs this idempotently
-- at API startup — apply manually only when running migrations by hand.
CREATE TABLE IF NOT EXISTS dispatch_load_versions (
    site_id    text NOT NULL,
    version    integer NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    created_by text NOT NULL DEFAULT '',
    hours      jsonb NOT NULL,
    changed    jsonb NOT NULL DEFAULT '[]',
    PRIMARY KEY (site_id, version)
);

INSERT INTO dispatch_load_versions (site_id, version, created_at, created_by, hours, changed)
SELECT DISTINCT ON (v.site_id) v.site_id, 1, v.confirmed_at, v.confirmed_by,
    COALESCE(v.model->'loads', '[]'::jsonb), COALESCE(v.model->'loads', '[]'::jsonb)
FROM dispatch_versions v
WHERE NOT EXISTS (SELECT 1 FROM dispatch_load_versions l WHERE l.site_id = v.site_id)
ORDER BY v.site_id, v.version DESC;
