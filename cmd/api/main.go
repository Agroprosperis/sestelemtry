package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/nesh/sestelemetry/internal/alerts"
	"github.com/nesh/sestelemetry/internal/api"
	"github.com/nesh/sestelemetry/internal/askoe"
	"github.com/nesh/sestelemetry/internal/bootstrap"
	"github.com/nesh/sestelemetry/internal/config"
	"github.com/nesh/sestelemetry/internal/crmreport"
	"github.com/nesh/sestelemetry/internal/dam"
	"github.com/nesh/sestelemetry/internal/economics"
	"github.com/nesh/sestelemetry/internal/fusionsolar"
	"github.com/nesh/sestelemetry/internal/fxrates"
	"github.com/nesh/sestelemetry/internal/oree"
	"github.com/nesh/sestelemetry/internal/outages"
	"github.com/nesh/sestelemetry/internal/pvplan"
	"github.com/nesh/sestelemetry/internal/storage"
)

func firstNonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func main() {
	listenAddr := flag.String("listen", ":8080", "HTTP listen address")
	defaultDB := flag.String("database-url", "", "PostgreSQL connection string (fallback if DATABASE_URL is unset)")
	allowOrigin := flag.String("allow-origin", "*", "Allowed CORS origin")
	configPath := flag.String("config", "", "YAML config path: its organizations are the object list and the scope of every role grant")
	fusionConfigPath := flag.String("fusionsolar-config", "", "Separate YAML with FusionSolar import defaults (optional; falls back to FUSIONSOLAR_CONFIG)")
	cookieSecure := flag.Bool("cookie-secure", false, "Mark the session cookie Secure (enable only when the dashboard is served over HTTPS)")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		dbURL = strings.TrimSpace(*defaultDB)
	}
	if dbURL == "" {
		log.Error("database_url missing", "hint", "set DATABASE_URL or -database-url")
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := storage.Open(ctx, dbURL)
	if err != nil {
		log.Error("db_open", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	// The API process is the sole writer of organization_tariffs (no
	// collector touches it), so we own its bootstrap. Idempotent —
	// running this on every start lets a fresh environment boot
	// without an external migration step.
	if err := storage.InitTariffsSchema(ctx, pool); err != nil {
		log.Error("db_init_tariffs", "err", err)
		os.Exit(1)
	}
	// Economics tables (date-versioned tariff schedule + persisted
	// hourly/daily results). Idempotent; also seeds the schedule from
	// any legacy single-blob organization_tariffs row.
	if err := storage.InitEconomicsSchema(ctx, pool); err != nil {
		log.Error("db_init_economics", "err", err)
		os.Exit(1)
	}
	// Canonical daily KPIs (getKpiStationDay) used to reconcile archive
	// economics against the FusionSolar UI totals. Idempotent.
	if err := storage.InitFusionKpiSchema(ctx, pool); err != nil {
		log.Error("db_init_fusionsolar_kpi", "err", err)
		os.Exit(1)
	}
	if err := storage.InitPlantInventorySchema(ctx, pool); err != nil {
		log.Error("db_init_plant_inventory", "err", err)
		os.Exit(1)
	}
	// Alert delivery settings edited on the notifications page. The API
	// is their only writer; alert-watchdog just reads them.
	if err := storage.InitAlertSettingsSchema(ctx, pool); err != nil {
		log.Error("db_init_alert_settings", "err", err)
		os.Exit(1)
	}
	// EMS edge ingest tables (batches, control decisions, events,
	// heartbeats, manifests). Idempotent; mirrored by 012_edge.sql.
	if err := storage.InitEdgeSchema(ctx, pool); err != nil {
		log.Error("db_init_edge", "err", err)
		os.Exit(1)
	}
	// Per-day PV plan cache behind /api/v1/pv-plan-summary (month/year
	// plan-vs-actual). Idempotent.
	if err := storage.InitPvPlanSchema(ctx, pool); err != nil {
		log.Error("db_init_pv_plan", "err", err)
		os.Exit(1)
	}
	// Dashboard accounts, sessions and role grants. Idempotent; mirrored
	// by 017_auth.sql.
	if err := storage.InitAuthSchema(ctx, pool); err != nil {
		log.Error("db_init_auth", "err", err)
		os.Exit(1)
	}
	// Counter stitching corrections and the counter_offset() function
	// every counter delta query calls. Idempotent; mirrored by
	// 020_counter_stitch.sql.
	if err := storage.InitCounterSchema(ctx, pool); err != nil {
		log.Error("db_init_counters", "err", err)
		os.Exit(1)
	}
	// Usage log of the AI assistant (daily limit + audit). Idempotent;
	// mirrored by 021_ai_chat.sql.
	if err := storage.InitAIChatSchema(ctx, pool); err != nil {
		log.Error("db_init_ai_chat", "err", err)
		os.Exit(1)
	}
	// Daily exchange rates for the economics currency switch and the
	// settings of their ERP source. Idempotent; mirrored by 024_fx_rates.sql.
	if err := storage.InitFxRatesSchema(ctx, pool); err != nil {
		log.Error("db_init_fx_rates", "err", err)
		os.Exit(1)
	}
	// The stations' e-svitlo cabinet accounts and planned outages.
	// Idempotent; mirrored by 027_outages.sql.
	if err := storage.InitOutagesSchema(ctx, pool); err != nil {
		log.Error("db_init_outages", "err", err)
		os.Exit(1)
	}
	// The alarm «СЕС дає значно менше прогнозу». Idempotent; mirrored by
	// 028_pv_alarm.sql.
	if err := storage.InitPvAlarmSchema(ctx, pool); err != nil {
		log.Error("db_init_pv_alarm", "err", err)
		os.Exit(1)
	}
	// The daily grid-outage reports to the CRM: switch and address, the
	// sites' ЄДРПОУ and sender ids (seeded for the known elevators) and the
	// ledger. Idempotent; mirrored by 030_crm_outage_reports.sql.
	if err := storage.InitCrmOutageSchema(ctx, pool); err != nil {
		log.Error("db_init_crm_outages", "err", err)
		os.Exit(1)
	}
	// A user's choices of how a screen looks, by site. Idempotent;
	// mirrored by 031_user_view_prefs.sql.
	if err := storage.InitViewPrefsSchema(ctx, pool); err != nil {
		log.Error("db_init_view_prefs", "err", err)
		os.Exit(1)
	}
	// A site's plan limits in force by default. Idempotent; mirrored by
	// 032_dispatch_plan_defaults.sql.
	if err := storage.InitDispatchDefaultsSchema(ctx, pool); err != nil {
		log.Error("db_init_dispatch_defaults", "err", err)
		os.Exit(1)
	}

	// The Telegram bot's switch, links and journal (users.phone comes
	// with the auth schema). Idempotent; mirrored by 033_telegram.sql.
	if err := storage.InitTelegramSchema(ctx, pool); err != nil {
		log.Error("db_init_telegram", "err", err)
		os.Exit(1)
	}

	store := api.NewStore(pool)
	// Boot-time feature detection: if the collector has run migration 004
	// (or InitContinuousAggregates), the daily CAGG is queryable and
	// month/year presets switch to the fast path. On a freshly upgraded
	// host where CAGG creation hasn't completed yet, we fall back to
	// scanning the raw hypertable so the dashboard never breaks.
	hasCAGG, err := storage.DailyCAGGAvailable(ctx, pool)
	if err != nil {
		log.Warn("db_caggs_probe", "err", err)
	}
	store.EnableDailyCAGG(hasCAGG)
	log.Info("api_features", "daily_cagg", hasCAGG)

	svc := api.NewHandlers(store, *allowOrigin)
	// Every route but the health probes, login and the edge uplink
	// needs a session. With no account yet, the first administrator of
	// every organization is the one AUTH_BOOTSTRAP_EMAIL /
	// AUTH_BOOTSTRAP_PASSWORD name, or admin/admin that must set its own
	// password before anything else opens.
	authn := api.NewAuth(api.NewAuthStore(pool), api.AuthOptions{CookieSecure: *cookieSecure, Log: log})
	svc.SetAuth(authn)
	svc.SetTelegram(api.NewTelegramStore(pool))
	bootstrapEmail := strings.TrimSpace(os.Getenv("AUTH_BOOTSTRAP_EMAIL"))
	bootstrapPassword := os.Getenv("AUTH_BOOTSTRAP_PASSWORD")
	if (bootstrapEmail == "") != (bootstrapPassword == "") {
		log.Warn("auth_bootstrap_incomplete", "hint", "set AUTH_BOOTSTRAP_EMAIL and AUTH_BOOTSTRAP_PASSWORD together; falling back to admin/admin")
	}
	switch result, err := authn.Bootstrap(ctx, bootstrapEmail, bootstrapPassword); {
	case err != nil:
		log.Error("auth_bootstrap", "err", err)
	case result == api.BootstrapFromEnv:
		log.Info("auth_bootstrap_admin_created", "email", bootstrapEmail)
	case result == api.BootstrapDefaultAdmin:
		log.Warn("auth_bootstrap_default_admin", "login", "admin", "hint", "sign in as admin/admin now and set a new password")
	}

	// EMS edge uplink: enabled only when per-site Bearer tokens exist
	// (EDGE_SITE_TOKENS="ab=tokenA,ze=tokenB"). During the shadow phase
	// edge telemetry lands under "<site><EDGE_ORG_SUFFIX>" (default
	// "-edge") so dashboards keep a single source while the VM
	// collector still polls the same SmartLoggers in parallel; set
	// EDGE_ORG_SUFFIX="" at cutover.
	var edgeIngest *api.EdgeIngest
	if tokens := api.ParseEdgeTokens(os.Getenv("EDGE_SITE_TOKENS")); len(tokens) > 0 {
		orgSuffix := "-edge"
		if v, ok := os.LookupEnv("EDGE_ORG_SUFFIX"); ok {
			orgSuffix = strings.TrimSpace(v)
		}
		edgeIngest = &api.EdgeIngest{
			Pool:      pool,
			Tokens:    tokens,
			OrgSuffix: orgSuffix,
			Log:       log,
		}
		svc.SetEdgeIngest(edgeIngest)
		log.Info("api_edge_ingest_enabled", "sites", len(tokens), "org_suffix", orgSuffix)
	}
	// Load org metadata from YAML so /api/v1/organizations can return
	// display names + coordinates. The organizations are also the scope
	// of every role grant and the object list /api/v1/auth/me hands the
	// dashboard, so without them nobody gets an object to pick. A
	// missing or malformed config is still not fatal: the edge uplink
	// must keep accepting telemetry.
	cfgPath := strings.TrimSpace(*configPath)
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(os.Getenv("CONFIG_PATH"))
	}
	if cfgPath == "" {
		log.Error("api_config_missing", "hint", "pass -config (or CONFIG_PATH): role grants are scoped to its organizations")
	}
	var loadedCfg *config.Root
	if cfgPath != "" {
		cfg, err := config.Load(cfgPath)
		if err != nil {
			log.Warn("api_config_load", "path", cfgPath, "err", err)
		} else {
			loadedCfg = cfg
			catalogs, err := bootstrap.LoadDeviceCatalogs(cfg)
			if err != nil {
				log.Warn("api_device_catalogs", "err", err, "hint", "a device whose catalog did not load feeds no energy flows")
			}
			svc.SetOrganizations(toOrganizationInfos(cfg.Organizations))
			svc.SetEnergyFlowOrgs(toEnergyFlowOrgs(cfg.Organizations, catalogs))
			// What the notifications page shows until an operator saves
			// it: the same YAML the watchdog falls back to, so the form
			// reflects the behaviour actually in force.
			svc.SetAlertFallback(
				alerts.SettingsFromConfig(cfg.Alerts),
				strings.TrimSpace(os.Getenv("SMTP_PASSWORD")),
			)
			if cfg.OREE.Enabled {
				// On-demand DAM refresh: a single attempt with no
				// backoff so an operator clicking the dashboard
				// button gets a result (or an explicit error) within
				// one HTTP round-trip instead of the multi-minute
				// retry window the daily collector uses. The
				// collector daemon already owns the scheduled
				// catch-up budget; this is the escape hatch.
				oreeClient := oree.NewClient(cfg.OREE.BaseURL, cfg.OREE.HTTPTimeout, cfg.OREE.UserAgent)
				fetcher := func(ctx context.Context, date time.Time, zone int) (int, error) {
					return dam.FetchAndStore(ctx, log, oreeClient, pool, date, zone, 1, 0)
				}
				svc.SetDAMFetcher(fetcher, cfg.OREE.Zone)
				log.Info("api_dam_refresh_enabled", "zone", cfg.OREE.Zone)
			}
			log.Info("api_config_loaded", "path", cfgPath, "organizations", len(cfg.Organizations))
		}
	}

	kyiv, err := time.LoadLocation("Europe/Kyiv")
	if err != nil {
		kyiv = time.UTC
	}
	// PV plan: the n8n flow for stations whose passport still selects
	// it, and the in-house model computed from Open-Meteo at 06:00 and
	// 18:00 for every served station whatever its source, so switching
	// a station from n8n finds its plan and history already there. Both
	// upstreams are where the «Прогноз СЕС» settings page says. Wired
	// before the edge planner loop, which reads the plan.
	pvStore := storage.NewPvPlanStore(pool)
	pvUpstreams := pvplan.NewUpstreams(pvStore)
	svc.SetPvPlanUpstreams(pvUpstreams)
	pvPlanner := pvplan.NewPlanner(pvStore, pvUpstreams, kyiv, log)
	if loadedCfg != nil {
		ids := make([]string, 0, len(loadedCfg.Organizations))
		coords := map[string]pvplan.Coordinates{}
		for _, o := range loadedCfg.Organizations {
			ids = append(ids, o.ID)
			if o.Location != nil {
				coords[o.ID] = pvplan.Coordinates{Latitude: o.Location.Latitude, Longitude: o.Location.Longitude}
			}
		}
		pvPlanner.SetOrganizations(ids, coords)
	}
	svc.SetPvPlanner(pvPlanner)
	go pvPlanner.Run(ctx)

	// Exchange rates: the ERP service set on the «Курси валют ERP» page,
	// one rate per Kyiv civil day kept in fx_rates. The sync rereads the
	// settings on every pass and a save there wakes it, so the account
	// takes effect without a restart; until it is filled in the sync idles.
	fxStore := storage.NewFxRatesStore(pool)
	fxSync := fxrates.NewSyncer(fxStore, kyiv, log)
	svc.SetFxRates(fxStore, fxSync)
	go fxSync.Run(ctx)

	// Planned grid outages: every hour each station whose passport holds
	// an e-svitlo cabinet is read, and a save on a passport wakes the read
	// at once. Like the rates, the sync rereads the accounts on every pass
	// and idles until one is filled in.
	outagesStore := storage.NewOutagesStore(pool)
	outagesSync := outages.NewSyncer(outagesStore, kyiv, log)
	svc.SetOutages(outagesStore, outagesSync)
	go outagesSync.Run(ctx)

	// Daily grid-outage reports to the CRM: once an hour (and at once after
	// a save on the settings page or a passport) the closed Kyiv days of
	// every site with a ЄДРПОУ and a sender id are posted. Switched off
	// until an administrator turns it on at «Звіти відключень у CRM».
	crmStore := storage.NewCrmOutageStore(pool)
	crmSync := crmreport.NewSyncer(crmStore, kyiv, log)
	svc.SetCrmOutages(crmStore, crmSync)
	go crmSync.Run(ctx)

	// Forward planner (edge level A): republishes manifest-lite with
	// plan.intervals for every edge site every 30 min. Tomorrow's DAM
	// prices land ~15:30 and are picked up within one tick; a content-
	// hash manifest_id makes unchanged plans no-ops, so the edge only
	// sees a new version when the plan actually moved.
	if edgeIngest != nil {
		if loadedCfg != nil && loadedCfg.OREE.Zone != 0 {
			edgeIngest.PlannerZone = loadedCfg.OREE.Zone
		}
		sites := make([]string, 0, len(edgeIngest.Tokens))
		for site := range edgeIngest.Tokens {
			sites = append(sites, site)
		}
		sort.Strings(sites)
		// 15 min rolling (spec: planner phase 2) — recompute from the
		// actual SOC and republish when the plan content changed.
		go svc.RunEdgePlannerLoop(ctx, sites, 15*time.Minute)
		log.Info("api_edge_planner_enabled", "sites", strings.Join(sites, ","))
		// «СЕС дає значно менше прогнозу» (ems_pv_underperformance_alarm.md).
		go svc.RunPvAlarmLoop(ctx, sites, 5*time.Minute)
	}

	// FusionSolar archive importer behind POST
	// /api/v1/fusionsolar/import. Always enabled — no secrets in env or
	// YAML; the operator enters the Northbound API access token (and
	// optional API base) on the import page and it travels in the
	// request body. The per-org device_host label mirrors what the
	// live collector stamps, so backfilled rows classify identically in
	// the energy-flow allocator.
	// Build the per-metric device_host map the importer stamps on
	// archive rows. Dual-SmartLogger sites (e.g. ze) scope PV/grid/load
	// and ESS counters to different hosts via per-device metric_keys; we
	// mirror that exactly so archived rows classify in the energy-flow
	// allocator like live ones. Metrics not scoped to a device fall back
	// to the org's first SmartLogger (the single-logger common case).
	hostsByOrg := map[string]fusionsolar.OrgHosts{}
	if loadedCfg != nil {
		for _, o := range loadedCfg.Organizations {
			devices := o.Devices()
			if len(devices) == 0 {
				continue
			}
			oh := fusionsolar.OrgHosts{
				Default:     archiveHost(devices),
				ByMetricKey: map[string]string{},
			}
			for _, d := range devices {
				host := strings.TrimSpace(d.Host)
				for _, mk := range d.MetricKeys {
					mk = strings.TrimSpace(mk)
					if mk == "" {
						continue
					}
					if _, exists := oh.ByMetricKey[mk]; !exists {
						oh.ByMetricKey[mk] = host
					}
				}
			}
			hostsByOrg[o.ID] = oh
		}
	}
	// The importer has no date guard: it protects live data per 24h
	// window by skipping any day that already has real telemetry.
	// Archive rows land in the past, under the counter stitcher's
	// watermark, so each import asks it to rebuild the org.
	requestStitchRebuild := func(ctx context.Context, orgID string, from time.Time) {
		if err := storage.RequestCounterRebuild(ctx, pool, orgID, from); err != nil {
			log.Error("counter_rebuild_request_failed", "organization_id", orgID, "err", err)
		}
	}
	importer := fusionsolar.NewImporter(pool, log, hostsByOrg)
	svc.SetFusionSolarImporter(func(ctx context.Context, orgID, accessToken, apiBase string, from, to time.Time, onProgress api.FusionProgressFunc) (any, error) {
		client := fusionsolar.NewClient(apiBase, accessToken, 60*time.Second)
		res, err := importer.Import(ctx, client, orgID, from, to, onProgress)
		if err == nil && res != nil && res.RowsWritten > 0 {
			requestStitchRebuild(ctx, orgID, from)
		}
		return res, err
	})
	askoeHosts := map[string]askoe.OrgHosts{}
	for id, oh := range hostsByOrg {
		askoeHosts[id] = askoe.OrgHosts{Default: oh.Default, ByMetricKey: oh.ByMetricKey}
	}
	askoeImporter := askoe.NewImporter(pool, log, askoeHosts)
	svc.SetAskoeImporter(func(ctx context.Context, orgID string, files []askoe.WorkbookFile, onProgress func(done, total int, label string)) (any, error) {
		res, err := askoeImporter.Import(ctx, orgID, files, onProgress)
		if err == nil && res != nil && res.RowsWritten > 0 {
			if from, perr := time.ParseInLocation("2006-01-02", res.From, kyiv); perr == nil {
				requestStitchRebuild(ctx, orgID, from)
			}
		}
		return res, err
	})
	// Server-side OAuth client so the import page only needs the
	// long-lived refresh token; the fixed app secret never leaves the
	// server. client_id defaults to fusionsolar.DefaultClientID.
	// FusionSolar connection defaults: a separate YAML file
	// (-fusionsolar-config / FUSIONSOLAR_CONFIG), with env vars as a
	// fallback for each field. The import page may leave matching fields
	// blank; any value posted in the request body still overrides these.
	fusionDefaults := api.FusionSolarDefaults{
		RefreshToken: strings.TrimSpace(os.Getenv("FUSIONSOLAR_REFRESH_TOKEN")),
		ClientID:     strings.TrimSpace(os.Getenv("FUSIONSOLAR_CLIENT_ID")),
		ClientSecret: strings.TrimSpace(os.Getenv("FUSIONSOLAR_CLIENT_SECRET")),
		OAuthBase:    strings.TrimSpace(os.Getenv("FUSIONSOLAR_OAUTH_BASE")),
		OAuthResolve: strings.TrimSpace(os.Getenv("FUSIONSOLAR_OAUTH_RESOLVE")),
		APIBase:      strings.TrimSpace(os.Getenv("FUSIONSOLAR_API_BASE")),
	}
	fusionCfgPath := strings.TrimSpace(*fusionConfigPath)
	if fusionCfgPath == "" {
		fusionCfgPath = strings.TrimSpace(os.Getenv("FUSIONSOLAR_CONFIG"))
	}
	if fusionCfgPath != "" {
		if s, err := fusionsolar.LoadSettings(fusionCfgPath); err != nil {
			if os.IsNotExist(err) {
				log.Warn("api_fusionsolar_config_missing", "path", fusionCfgPath)
			} else {
				log.Error("api_fusionsolar_config_load", "path", fusionCfgPath, "err", err)
				os.Exit(1)
			}
		} else {
			// File values take precedence over env for any non-empty field.
			fusionDefaults.RefreshToken = firstNonEmptyStr(s.RefreshToken, fusionDefaults.RefreshToken)
			fusionDefaults.ClientID = firstNonEmptyStr(s.ClientID, fusionDefaults.ClientID)
			fusionDefaults.ClientSecret = firstNonEmptyStr(s.ClientSecret, fusionDefaults.ClientSecret)
			fusionDefaults.OAuthBase = firstNonEmptyStr(s.OAuthBase, fusionDefaults.OAuthBase)
			fusionDefaults.OAuthResolve = firstNonEmptyStr(s.OAuthResolve, fusionDefaults.OAuthResolve)
			fusionDefaults.APIBase = firstNonEmptyStr(s.APIBase, fusionDefaults.APIBase)
			log.Info("api_fusionsolar_config_loaded", "path", fusionCfgPath)
		}
	}
	svc.SetFusionSolarDefaults(fusionDefaults)
	log.Info("api_fusionsolar_import_enabled",
		"refresh_token_configured", fusionDefaults.RefreshToken != "",
		"client_secret_configured", fusionDefaults.ClientSecret != "",
		"oauth_resolve_pinned", fusionDefaults.OAuthResolve != "")

	// Server-side economics: compute + persist + read-through serve.
	// The backend adapter reuses the energy-flow allocator and the
	// store queries; the service owns the date-versioned tariffs and
	// the economics_hourly / economics_daily tables. Groups (one
	// elevator over several loggers) read as their members added up.
	econSvc := economics.NewService(economics.InGroups(api.NewEconomicsBackend(svc, store), economics.Groups))
	econSvc.SetGroupGenErrorLog(func(groupID, date string, err error) {
		log.Warn("economics_group_gen_failed", "group_id", groupID, "date", date, "err", err)
	})
	// When the economics-recompute daemon is enabled it keeps the
	// current (non-final) day warm in economics_daily. Let the
	// read-through serve that cache while it is fresh (2x the daemon's
	// refresh interval, so a single missed tick still counts as fresh)
	// instead of paying a slow live recompute on every dashboard read.
	// Disabled (window 0) when the scheduler isn't configured, so the
	// API keeps recomputing non-final days live as before.
	if loadedCfg != nil && loadedCfg.Economics.Enabled {
		window := 2 * loadedCfg.Economics.TodayInterval
		econSvc.SetFreshTodayWindow(window)
		log.Info("api_economics_fresh_today_window", "window", window.String())
	}
	svc.SetEconomicsService(econSvc)
	log.Info("api_economics_enabled")

	// AI assistant behind POST /api/v1/chat. Its key, model and limit
	// live in ai_settings, edited on the dashboard's «ШІ-асистент» page,
	// and take effect without a restart; the key never leaves the
	// server.
	svc.SetAssistant(api.AssistantOptions{Usage: api.NewChatUsageStore(pool)})

	server := &http.Server{
		Addr:              *listenAddr,
		Handler:           svc.Router(),
		MaxHeaderBytes:    1 << 20, // 1 MiB
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("api_start", "listen", *listenAddr)
		errCh <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			log.Error("listen", "err", err)
			os.Exit(1)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Error("shutdown", "err", err)
	}
}

// toEnergyFlowOrgs projects the YAML config's Organization entries
// into the energy-flow recompute shape (ID, ess_discharge_sign, per
// device host → role mapping). The mapping mirrors the collector's
// startup classification so a backfill replays the exact role
// assignment a live poll cycle would have produced. Orgs that don't
// cover both PV and ESS accumulators are still included — the
// handler tolerates them and just produces no flow output rather
// than failing — because they may have switched topology over time
// and historical samples for the older topology are still valid
// inputs.
func toEnergyFlowOrgs(orgs []config.Organization, catalogs map[string]bootstrap.DeviceCatalog) []api.EnergyFlowOrg {
	out := make([]api.EnergyFlowOrg, 0, len(orgs))
	for _, o := range orgs {
		devices := o.Devices()
		mapped := make([]api.EnergyFlowDevice, 0, len(devices))
		for _, d := range devices {
			role := bootstrap.DeviceRole(d, catalogs)
			mapped = append(mapped, api.EnergyFlowDevice{
				Host: strings.TrimSpace(d.Host),
				Role: string(role),
			})
		}
		out = append(out, api.EnergyFlowOrg{
			ID:               o.ID,
			EssDischargeSign: o.EssDischargeSign,
			EssMaxPowerKw:    o.EssMaxPowerKw,
			Devices:          mapped,
		})
	}
	return out
}

// archiveHost is the device_host FusionSolar archive rows get when no
// device whitelists their metric: the org's first SmartLogger, never a
// device with its own catalog (Encombi), which FusionSolar does not know.
func archiveHost(devices []config.ModbusDevice) string {
	for _, d := range devices {
		if !d.OwnCatalog() {
			return strings.TrimSpace(d.Host)
		}
	}
	return strings.TrimSpace(devices[0].Host)
}

// toOrganizationInfos projects the YAML config's Organization entries
// into the public, dashboard-safe shape served by /api/v1/organizations.
// Modbus connection details are intentionally dropped — the dashboard
// has no business knowing IPs and unit IDs.
func toOrganizationInfos(orgs []config.Organization) []api.OrganizationInfo {
	out := make([]api.OrganizationInfo, 0, len(orgs))
	for _, o := range orgs {
		info := api.OrganizationInfo{ID: o.ID, Name: o.Name}
		if o.Location != nil {
			info.Location = &api.LocationInfo{
				Latitude:  o.Location.Latitude,
				Longitude: o.Location.Longitude,
				City:      o.Location.City,
			}
		}
		out = append(out, info)
	}
	return out
}
