-- The CRM outage reports read the grid of the oblenergo from the incomers'
-- voltage relays (РН1, РН2 in encombi_di_bits) where a site's mask is set,
-- not from the mains breakers: an island may go on with the grid back on
-- an incomer. Mirror of storage.InitCrmOutageSchema, which adds these
-- idempotently at API startup (and gives the seeded sites their mask once)
-- — apply manually only when running migrations by hand.
ALTER TABLE crm_outage_sites ADD COLUMN IF NOT EXISTS grid_voltage_mask integer NOT NULL DEFAULT 0;
ALTER TABLE crm_outage_reports ADD COLUMN IF NOT EXISTS signal text NOT NULL DEFAULT '';
UPDATE crm_outage_sites SET grid_voltage_mask = 192 WHERE organization_id IN ('ze', 'ab') AND grid_voltage_mask = 0;
