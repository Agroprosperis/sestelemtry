package api

const swaggerHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>SESTelemetry API Docs</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js" crossorigin></script>
  <script>
    window.ui = SwaggerUIBundle({
      url: "/swagger/openapi.yaml",
      dom_id: "#swagger-ui",
      deepLinking: true,
      presets: [SwaggerUIBundle.presets.apis],
      layout: "BaseLayout"
    });
  </script>
</body>
</html>
`

const openAPISpecYAML = `openapi: 3.0.3
info:
  title: SESTelemetry API
  version: 1.0.0
  description: |
    API for dashboard graphics (timeseries) and current values for external resources.

    Every route except /healthz, /readyz, login/logout and the edge uplink
    (Bearer token) needs the ses_session cookie from POST /api/v1/auth/login.
    POST, PUT and DELETE requests must also send an X-Requested-With header.
    Routes return 401 without a session and 403 when the caller's roles don't
    cover the organization in organization_id / site_id. The factory account
    admin/admin (created when no account exists) gets 403 everywhere except
    /api/v1/auth/me and /api/v1/auth/password until it sets its own password.
servers:
  - url: http://localhost:8080
paths:
  /api/v1/auth/login:
    post:
      summary: Sign in
      operationId: login
      description: |
        Checks the credentials and sets the session cookie. Five failed
        attempts lock the email out for 15 minutes.
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [email, password]
              properties:
                email:
                  type: string
                password:
                  type: string
      responses:
        "200":
          description: Signed in; same body as /api/v1/auth/me
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/AuthMe"
        "401":
          description: Wrong email or password
        "403":
          description: Account disabled, or the X-Requested-With header is missing
        "429":
          description: Too many failed attempts (see Retry-After)
  /api/v1/auth/logout:
    post:
      summary: Sign out
      operationId: logout
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      responses:
        "204":
          description: Session ended and cookie cleared
  /api/v1/auth/me:
    get:
      summary: Signed-in user and their permissions per organization
      operationId: getMe
      security:
        - sessionCookie: []
      responses:
        "200":
          description: Current principal
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/AuthMe"
        "401":
          description: Not signed in
  /api/v1/auth/password:
    post:
      summary: Change own password
      operationId: changePassword
      description: Signs the user out of every other session.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [current_password, new_password]
              properties:
                current_password:
                  type: string
                new_password:
                  type: string
                  minLength: 10
      responses:
        "204":
          description: Password changed
        "400":
          description: New password too short or too long
        "403":
          description: Current password is wrong
  /api/v1/auth/phone:
    get:
      summary: Own phone number for the Telegram bot
      operationId: getOwnPhone
      security:
        - sessionCookie: []
      responses:
        "200":
          description: The number (E.164, or empty) and whether a Telegram account is linked
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/AuthPhone"
    put:
      summary: Set or clear own phone number
      operationId: putOwnPhone
      description: |
        The Telegram bot links the Telegram account that shares a contact
        with this number. Setting a number needs the current password;
        an empty phone clears it. A change drops the Telegram link. At
        most three changes a day.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                phone:
                  type: string
                  example: "+380501234567"
                current_password:
                  type: string
      responses:
        "200":
          description: The number now in force
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/AuthPhone"
        "400":
          description: Not a phone number
        "403":
          description: Current password is wrong
        "409":
          description: The number can't be used (another account has it)
        "429":
          description: Changed too often, or the password check is locked
  /api/v1/telegram-settings:
    get:
      summary: The Telegram bot's settings (administrators of every organization)
      operationId: getTelegramSettings
      description: |
        The bot token is never included; bot_token_configured only
        reports whether one is stored, bot_username whose it is.
      security:
        - sessionCookie: []
      responses:
        "200":
          description: Settings
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/TelegramSettings"
    put:
      summary: Save the Telegram bot's settings
      operationId: putTelegramSettings
      description: |
        bot_token omitted or null keeps the stored token; an empty string
        clears it; a new one is checked with Telegram (getMe) before it
        is stored. The bot can't be enabled without a token. The
        telegram-bot service reads the settings from the database and
        picks a change up within half a minute, a new token included.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                enabled:
                  type: boolean
                allow_user_ids:
                  type: array
                  items:
                    type: integer
                bot_token:
                  type: string
                  nullable: true
                  description: Write-only. Omit to keep the stored token; "" clears it.
      responses:
        "200":
          description: Settings now in force
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/TelegramSettings"
        "400":
          description: Not a bot token, Telegram refused it, or enabled without a token (Ukrainian text)
        "502":
          description: Telegram could not be reached to check the token
  /api/v1/users:
    get:
      summary: List accounts (administrators of every organization)
      operationId: listUsers
      security:
        - sessionCookie: []
      responses:
        "200":
          description: Accounts with their grants
          content:
            application/json:
              schema:
                type: object
                properties:
                  users:
                    type: array
                    items:
                      $ref: "#/components/schemas/User"
    post:
      summary: Create an account
      operationId: createUser
      description: The password is temporary; the user sets their own at the first sign-in.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [email, password]
              properties:
                email:
                  type: string
                name:
                  type: string
                password:
                  type: string
                  minLength: 10
                grants:
                  type: array
                  items:
                    $ref: "#/components/schemas/Grant"
      responses:
        "201":
          description: Account created
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/User"
        "400":
          description: Invalid email, password, role or organization
        "409":
          description: Email already registered
    put:
      summary: Change an account
      operationId: updateUser
      description: |
        Only the fields present change. A new password, new grants or
        disabling sign the account out everywhere. A password set for
        another account is temporary, like one given at creation. The last
        enabled administrator of every organization can't be disabled or
        demoted.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
        - name: user_id
          in: query
          required: true
          schema:
            type: integer
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                name:
                  type: string
                disabled:
                  type: boolean
                password:
                  type: string
                  description: Empty keeps the current password.
                grants:
                  type: array
                  items:
                    $ref: "#/components/schemas/Grant"
                phone:
                  type: string
                  description: Only the empty string, which takes the user's number and Telegram link away; the user sets a number themselves.
      responses:
        "200":
          description: Account updated
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/User"
        "404":
          description: No such account
        "409":
          description: Would leave no enabled administrator of every organization
    delete:
      summary: Delete an account
      operationId: deleteUser
      description: |
        Removes the account together with its sessions and grants. Neither
        your own account nor the last enabled administrator of every
        organization can be deleted.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
        - name: user_id
          in: query
          required: true
          schema:
            type: integer
      responses:
        "204":
          description: Account deleted
        "404":
          description: No such account
        "409":
          description: Your own account, or the last enabled administrator of every organization
  /healthz:
    get:
      summary: Health check
      operationId: healthz
      responses:
        "200":
          description: Service is healthy
          content:
            application/json:
              schema:
                type: object
                properties:
                  status:
                    type: string
                    example: ok
  /api/v1/dashboard-config:
    get:
      summary: Dashboard metric configuration
      operationId: getDashboardConfig
      responses:
        "200":
          description: Dashboard cards and chart metric definitions
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/DashboardConfig"
  /api/v1/organizations:
    get:
      summary: Public organization metadata
      operationId: listOrganizations
      description: |
        Returns the list of configured organizations with their public
        metadata (id, display name, optional location). Sourced from
        the server YAML config; Modbus connection details are
        intentionally omitted. The dashboard uses this to populate the
        organization switcher and to look up coordinates for per-site
        features such as the weather widget.
      responses:
        "200":
          description: Organizations list
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/OrganizationsResponse"
  /api/v1/current:
    get:
      summary: Current metric values
      operationId: getCurrentValues
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
          description: Organization identifier
        - name: metric_keys
          in: query
          required: false
          schema:
            type: string
          description: Comma-separated list of metric keys
        - name: at
          in: query
          required: false
          schema:
            type: string
            format: date-time
          description: |
            Optional RFC3339 timestamp. When provided, returns the latest
            sample at or before this instant for each metric (snapshot
            lookup). When omitted, returns the most recent sample.
      responses:
        "200":
          description: Current values for requested metrics
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/CurrentResponse"
        "400":
          description: Missing required query parameter
          content:
            text/plain:
              schema:
                type: string
                example: organization_id is required
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
  /api/v1/dam-prices:
    get:
      summary: Day-Ahead Market hourly prices and volumes
      operationId: getDAMPrices
      description: |
        Returns hourly Day-Ahead Market (RDN) records collected from
        oree.com.ua. Records are available for delivery dates that the
        dam-collector has already fetched. Numeric fields may be omitted
        when the source XLS lacks a value for that hour.
      parameters:
        - name: zone
          in: query
          required: false
          schema:
            type: integer
            default: 2
            minimum: 1
            maximum: 99
          description: Trading zone (1 = Burshtyn island, 2 = unified UA grid)
        - name: from
          in: query
          required: false
          schema:
            type: string
            format: date
          description: Inclusive lower bound for delivery_date (YYYY-MM-DD). Defaults to today UTC.
        - name: to
          in: query
          required: false
          schema:
            type: string
            format: date
          description: Inclusive upper bound for delivery_date (YYYY-MM-DD). Defaults to from.
      responses:
        "200":
          description: DAM hourly rows for the requested zone and date range
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/DAMPricesResponse"
        "400":
          description: Invalid query parameters
          content:
            text/plain:
              schema:
                type: string
                example: from must be YYYY-MM-DD
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
  /api/v1/plant-inventory:
    get:
      summary: Latest plant passport / inventory snapshot
      operationId: getPlantInventory
      description: |
        Returns the newest rare Modbus plant-inventory snapshot for an
        organization (rated PV/ESS, ESS count, SOH, control mode). 404
        when the collector has not written a snapshot yet.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      responses:
        "200":
          description: Latest inventory snapshot
          content:
            application/json:
              schema:
                type: object
        "400":
          description: Missing organization_id
        "404":
          description: No snapshot yet
  /api/v1/generator:
    get:
      summary: Generator passport (Encombi)
      operationId: getGeneratorPassport
      description: |
        The station passport's «Генератор» block: the last non-zero
        rating, the generator meter, the last run, the Encombi address,
        firmware and its newest sample. has_generator is false for a
        site without an Encombi. The fuel price comes from the tariff
        schedule, not from here.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      responses:
        "200":
          description: Generator passport
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/GeneratorPassport"
        "400":
          description: Missing organization_id
  /api/v1/weather-forecast:
    get:
      summary: Cached Open-Meteo forecast for an organization
      operationId: getWeatherForecast
      description: |
        Returns the hourly + daily Open-Meteo forecast cached by the
        weather-collector service for the given organization. Empty
        hourly/daily arrays mean the collector hasn't populated this
        org / range yet — clients should fall back to fetching the
        forecast directly from Open-Meteo in that case.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
        - name: from
          in: query
          required: false
          schema:
            type: string
            format: date
          description: Inclusive lower bound (YYYY-MM-DD). Defaults to today UTC.
        - name: to
          in: query
          required: false
          schema:
            type: string
            format: date
          description: Inclusive upper bound (YYYY-MM-DD). Defaults to from+2d. Max span 31 days.
      responses:
        "200":
          description: Cached hourly + daily forecast rows
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/WeatherForecastResponse"
        "400":
          description: Invalid query parameters
          content:
            text/plain:
              schema:
                type: string
                example: organization_id is required
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
  /api/v1/energy-flow-hourly:
    get:
      summary: Hourly directional energy flows (on-the-fly compute)
      operationId: getEnergyFlowHourly
      description: |
        Splits the requested calendar day (in the supplied timezone)
        into 24 one-hour windows and runs the same on-the-fly
        Recompute() that backs /api/v1/energy-summary on each window.
        Returns the four directional flow totals (pv_to_ess_kwh,
        grid_to_ess_kwh, ess_to_load_kwh, ess_to_grid_kwh) plus the
        per-hour ESS charge / discharge deltas needed to derive the
        hourly load via energy balance.

        The per-hour totals sum back to the daily totals served by
        /api/v1/energy-summary.flows for the same day, so the
        dashboard's economics view and the existing "Перетік за день"
        card stay arithmetically consistent.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
        - name: date
          in: query
          required: true
          schema:
            type: string
            format: date
          description: Calendar day (YYYY-MM-DD) interpreted in tz.
        - name: tz
          in: query
          required: false
          schema:
            type: string
            default: UTC
          description: |
            IANA timezone used to define the day boundaries
            (e.g. Europe/Kyiv). Unknown zones return 400.
      responses:
        "200":
          description: 24 hourly rows in the requested timezone
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/EnergyFlowHourlyResponse"
        "400":
          description: Invalid or missing query parameters
          content:
            text/plain:
              schema:
                type: string
                example: date must be YYYY-MM-DD
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
  /api/v1/pv-plan-summary:
    get:
      summary: Planned PV generation for a period (plan vs actual)
      operationId: getPvPlanSummary
      description: |
        Sums the per-day generation forecast over the requested window so
        month and year views can compare plan against actual the way the
        day view already does from the hourly forecast it plots.

        The station passport's "source" picks where the days come from,
        and "source" in the response says which answered. On "model" they
        are the in-house model's day-ahead plans (pv_plan_hourly). On
        "n8n" they come from the n8n flow, one call per civil day, cached
        in pv_plan_daily: a past day's forecast never changes, so that
        cache is permanent for everything but today, which is refreshed
        every 30 minutes. Days still missing when the request arrives are
        fetched inline within a bounded budget; a cold year therefore
        fills over the first few polls.

        The "to" edge is clamped to today because the flow only
        forecasts about two weeks ahead: a full-month plan against
        elapsed-month actuals would read as a collapse in performance.
        Today counts whole, matching the day view.

        "supported" is false for organizations the flow has no site code
        for, which the dashboard uses to hide the comparison instead of
        showing a plan of zero. "days_covered" below "days_expected"
        means part of the period predates the flow's own history, so the
        sum understates the period and clients should say so.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
        - name: from
          in: query
          required: true
          schema:
            type: string
            format: date-time
        - name: to
          in: query
          required: true
          schema:
            type: string
            format: date-time
          description: Exclusive end of the window.
        - name: tz
          in: query
          required: false
          schema:
            type: string
            default: UTC
          description: |
            IANA timezone whose civil days the per-day plans are keyed
            by (e.g. Europe/Kyiv). Unknown zones return 400.
      responses:
        "200":
          description: Planned generation and its day coverage
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/PvPlanSummaryResponse"
        "400":
          description: Invalid or missing query parameters
          content:
            text/plain:
              schema:
                type: string
                example: to must be after from
  /api/v1/pv-forecast:
    get:
      summary: Hourly planned PV generation for one day
      operationId: getPvForecast
      description: |
        The hourly plan the day chart and the CSV export plot, from the
        source the station passport selects. On "model" it is the
        day-ahead plan (frozen the evening before; the one plan-vs-actual
        compares against). On "n8n" it is read from the flow through a
        server-side cache (30 minutes for today and later, a day for past
        days), so the browser never calls n8n itself.

        "supported" is false when the selected source has nothing for the
        station (no n8n code, or no enabled orientations). An empty
        "hours" with "supported" true means no plan was computed for that
        day. "whole_elevator" marks a day the station's planes describe
        the whole elevator rather than the site.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
        - name: date
          in: query
          required: true
          schema:
            type: string
            format: date
        - name: tz
          in: query
          required: false
          schema:
            type: string
            default: UTC
      responses:
        "200":
          description: The day's plan, hour by hour
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/PvForecastResponse"
        "400":
          description: Invalid or missing query parameters
  /api/v1/pv-orientations:
    get:
      summary: Station PV plan passport
      operationId: getPvOrientations
      description: |
        The passport of the in-house PV plan model: the source switch
        ("n8n" or "model"), station-level inputs (coordinates, inverter
        AC limit, module temperature coefficient, the optional
        "whole_elevator_from" day) and the orientations (tilt, azimuth,
        module count and wattage). "station" is null when the station has
        no passport yet. "today" compares today's plan of both sources,
        "defaults" are the config.yaml coordinates used when the passport
        leaves them empty, and "history_job" is the plan-history rebuild
        status. Requires service or technical.write on the organization.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      responses:
        "200":
          description: The passport
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/PvStationResponse"
    put:
      summary: Save the station PV plan passport
      operationId: putPvOrientations
      description: |
        Replaces the passport (station fields and every orientation) in
        one transaction and journals the difference. Today's and
        tomorrow's model plans are recomputed in the background; today's
        frozen day-ahead plan is left as it was. Refuses "model" without
        an inverter limit and an enabled orientation, and "n8n" for a
        station the flow has no code for. Requires technical.write.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/PvStation"
      responses:
        "200":
          description: The saved passport
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/PvStationResponse"
        "400":
          description: The passport can't be used (message in Ukrainian)
  /api/v1/pv-orientations/history:
    get:
      summary: Journal of passport edits
      operationId: getPvOrientationsHistory
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      responses:
        "200":
          description: Edits, newest first
          content:
            application/json:
              schema:
                type: object
                properties:
                  organization_id:
                    type: string
                  entries:
                    type: array
                    items:
                      type: object
                      properties:
                        at:
                          type: string
                          format: date-time
                        by:
                          type: string
                        changes:
                          type: array
                          items:
                            type: object
                            properties:
                              field:
                                type: string
                              orientation:
                                type: integer
                              from: {}
                              to: {}
  /api/v1/pv-plan/history:
    get:
      summary: Status of the plan-history rebuild
      operationId: getPvPlanHistory
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      responses:
        "200":
          description: The latest rebuild since the API started
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/PvPlanHistoryStatus"
    post:
      summary: Rebuild the model's day-ahead plan for past days
      operationId: postPvPlanHistory
      description: |
        Recomputes the model's day-ahead plan for past days from Open-Meteo
        Previous Runs (the value forecast 24 hours ahead), in the
        background, and returns at once. Without from/to it runs from the
        station's first telemetry day to yesterday. One rebuild per
        station at a time; asking again while one runs returns its status.
        Every station with a passport is rebuilt once automatically after
        the first start. Requires technical.write.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
        - name: from
          in: query
          required: false
          schema:
            type: string
            format: date
        - name: to
          in: query
          required: false
          schema:
            type: string
            format: date
      responses:
        "202":
          description: The rebuild's status
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/PvPlanHistoryStatus"
        "400":
          description: The station has no orientations to model
  /api/v1/uze-plan:
    get:
      summary: Recommended УЗЕ (BESS) dispatch for one day
      operationId: getUzePlan
      description: |
        Returns the hourly battery schedule an optimally-run system would
        have followed on the requested day, solved by the same
        dynamic-programming optimizer (project_net accounting) that backs
        the monthly "факт vs оптимум" reserve.

        For today and past days this is a retrospective benchmark: the
        optimizer runs on the day's ACTUAL PV, load and РДН prices, so it
        answers "how should the battery have been run". For the next civil
        day in tz it plans ahead on today's consumption profile, the PV
        generation forecast and that day's РДН prices, and adds the
        FORECAST_LOAD warning. Hours without a РДН price are not tradable
        and the battery holds through them.

        recommended_ess_kw is signed like the telemetry metric
        active_ess_power_kw (positive = discharge, negative = charge) and,
        because buckets are hourly, equals the kWh moved in that hour.
        soc_pct is the modelled state of charge at the END of the hour on
        the pack's 10-90% operating band.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
        - name: date
          in: query
          required: true
          schema:
            type: string
            format: date
          description: Calendar day (YYYY-MM-DD) interpreted in tz.
        - name: tz
          in: query
          required: false
          schema:
            type: string
            default: UTC
          description: |
            IANA timezone used to define the day boundaries
            (e.g. Europe/Kyiv). Unknown zones return 400.
      responses:
        "200":
          description: |
            The day's recommended dispatch. available=false (with an empty
            hours array) when the day has no usable telemetry or the SOC
            window is degenerate.
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/UzePlanResponse"
        "400":
          description: Invalid or missing query parameters
          content:
            text/plain:
              schema:
                type: string
                example: date must be YYYY-MM-DD
        "503":
          description: Economics service not configured
          content:
            text/plain:
              schema:
                type: string
                example: economics service not configured
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
  /api/v1/registers:
    get:
      summary: Modbus register metadata for export annotation
      operationId: getRegisters
      description: |
        Returns the metric_key → vendor-documented Modbus metadata
        (register address, data_type, gain) the dashboard uses to
        annotate CSV headers in bucketed exports. Static map; the
        body changes only when the upstream registers/*.yaml catalog
        is updated and the API map is re-synced.
      responses:
        "200":
          description: metric_key → RegisterMeta map
          content:
            application/json:
              schema:
                type: object
                properties:
                  metadata:
                    type: object
                    additionalProperties:
                      type: object
                      properties:
                        address:
                          type: integer
                          example: 40388
                        data_type:
                          type: string
                          example: UINT32
                        gain:
                          type: number
                          format: double
                          example: 0.001
                      required: [address, data_type, gain]
                required: [metadata]
  /api/v1/samples:
    get:
      summary: Raw telemetry_samples export (CSV)
      operationId: getSamples
      description: |
        Streams the raw per-poll rows from telemetry_samples that match
        the request as a CSV file (text/csv; charset=utf-8 with a
        leading UTF-8 BOM). Used by the dashboard's "Сирі дані" export
        mode when an analyst needs the un-bucketed sample stream
        rather than the aggregates from /api/v1/timeseries.

        The body is a header row
        time,metric_key,modbus_register,data_type,gain,value,labels
        followed by one row per sample. modbus_register/data_type/
        gain replicate the vendor metadata for the metric_key (empty
        when the metric isn't backed by a Modbus register). labels is
        a JSON object when the sample carries label dimensions and
        empty otherwise. Rows are ordered by metric_key ASC, time ASC
        (metric-major): this streams straight off the
        (organization_id, metric_key, time) index without a global
        sort, so large multi-week pulls don't time out. Consumers that
        need a time-major view should sort client-side.

        Hard limits keep a misclick from streaming gigabytes:
          * range must be <= 31 days,
          * at most 32 metric_keys per request,
          * at most 1_000_000 rows per request (default 100_000).

        When the matched data exceeds limit the body ends with a
        sentinel row __TRUNCATED__,,<limit>,{...} so the dashboard
        can detect the partial export and warn the user. The HTTP
        Fetch API does not surface trailers, so signaling truncation
        in the body is the only channel that survives reliably.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
        - name: metric_keys
          in: query
          required: true
          schema:
            type: string
          description: Comma-separated list of metric keys (max 20)
        - name: from
          in: query
          required: true
          schema:
            type: string
            format: date-time
          description: Inclusive lower bound (RFC3339)
        - name: to
          in: query
          required: true
          schema:
            type: string
            format: date-time
          description: Exclusive upper bound (RFC3339); to-from must be ≤ 31 days
        - name: limit
          in: query
          required: false
          schema:
            type: integer
            minimum: 1
            maximum: 1000000
            default: 100000
          description: Maximum rows to return; the response is truncated when more data matches.
        - name: tz
          in: query
          required: false
          schema:
            type: string
            default: UTC
          description: |
            IANA timezone name used to render the CSV "time" column
            (e.g. Europe/Kyiv -> +03:00 offset). Defaults to UTC.
            Unknown zone names produce a 400 -- typos must not silently
            fall back to UTC and mask phantom drift.
      responses:
        "200":
          description: CSV stream of telemetry_samples rows
          content:
            text/csv:
              schema:
                type: string
        "400":
          description: Invalid or missing query parameters
          content:
            text/plain:
              schema:
                type: string
                example: range must be <= 744h0m0s
  /api/v1/timeseries:
    get:
      summary: Timeseries for chart graphics
      operationId: getTimeseries
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
          description: Organization identifier
        - name: metric_key
          in: query
          required: false
          schema:
            type: string
          description: Single metric key
        - name: metric_keys
          in: query
          required: false
          schema:
            type: string
          description: Comma-separated list of metric keys
        - name: from
          in: query
          required: false
          schema:
            type: string
            format: date-time
          description: Start timestamp (RFC3339)
        - name: to
          in: query
          required: false
          schema:
            type: string
            format: date-time
          description: End timestamp (RFC3339)
        - name: bucket
          in: query
          required: false
          schema:
            type: string
            default: 15 minutes
          description: Aggregation bucket interval
        - name: tz
          in: query
          required: false
          schema:
            type: string
            default: UTC
          description: IANA timezone used to align bucket boundaries (e.g. Europe/Kyiv)
      responses:
        "200":
          description: Timeseries points for chart rendering
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/TimeseriesResponse"
        "400":
          description: Invalid or missing query parameters
          content:
            text/plain:
              schema:
                type: string
                example: metric_key or metric_keys is required
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
  /api/v1/organization-tariffs:
    get:
      summary: Persisted economics tariff bundle for an organization
      operationId: getOrganizationTariffs
      description: |
        Returns the per-org tariff settings the economics dashboard
        uses to compute baseline / actual cost columns. Returns 404
        when the org has never saved a tariff bundle — the frontend
        treats that as "use bundled defaults" and only persists when
        the analyst edits the form.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      responses:
        "200":
          description: Persisted tariff bundle
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/OrgTariffs"
        "400":
          description: Missing organization_id
          content:
            text/plain:
              schema:
                type: string
                example: organization_id is required
        "404":
          description: No tariffs saved for this organization
          content:
            text/plain:
              schema:
                type: string
                example: tariffs not found
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
    put:
      summary: Save the economics tariff bundle for an organization
      operationId: putOrganizationTariffs
      description: |
        Replaces the persisted tariff bundle for the given org
        (last-writer-wins). All numeric fields must be finite;
        export_discount and vat_rate are 0..1 fractions;
        ess_capacity_kwh must be > 0; everything else must be >= 0.
        Unknown JSON fields are rejected so a frontend out of sync
        with the API DTO fails loudly rather than silently dropping
        data.
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/OrgTariffs"
      responses:
        "204":
          description: Tariffs saved
        "400":
          description: Missing organization_id, malformed body, or out-of-range field
          content:
            text/plain:
              schema:
                type: string
                example: vat_rate must be in [0, 1]
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
  /api/v1/alert-settings:
    get:
      summary: Site-wide alert delivery settings
      operationId: getAlertSettings
      description: |
        Returns the SMTP server, thresholds and default recipient list
        used by alert-watchdog. The SMTP password is never included;
        smtp_password_configured only reports whether one is stored.
        When nothing has been saved, the payload is the "alerts:" block
        from config.yaml (saved=false) so the settings page shows the
        behaviour currently in force instead of blanks.
      responses:
        "200":
          description: Alert settings
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/AlertSettings"
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
    put:
      summary: Save the site-wide alert delivery settings
      operationId: putAlertSettings
      description: |
        Replaces the settings (last-writer-wins). Durations are Go
        duration strings ("10m"). repeat_interval 0 disables reminders.
        smtp_password is optional: omitted keeps the stored password,
        "" clears it, any other value replaces it. Unknown JSON fields
        are rejected.
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/AlertSettingsUpdate"
      responses:
        "204":
          description: Settings saved
        "400":
          description: Malformed body or invalid value
          content:
            text/plain:
              schema:
                type: string
                example: stale_after (5m0s) must be >= check_interval (30m0s)
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
  /api/v1/alert-settings/test-email:
    post:
      summary: Send a test alert email
      operationId: postAlertTestEmail
      description: |
        Delivers a test message to the addresses that would receive a
        real alert, ignoring the enabled switches. With organization_id
        the organization's effective list is used; without it, the
        default one.
      parameters:
        - name: organization_id
          in: query
          required: false
          schema:
            type: string
      responses:
        "200":
          description: Message accepted by the relay
          content:
            application/json:
              schema:
                type: object
                properties:
                  recipients:
                    type: array
                    items:
                      type: string
                required: [recipients]
        "400":
          description: No recipients configured or unusable SMTP settings
          content:
            text/plain:
              schema:
                type: string
                example: no recipients configured
        "502":
          description: The mail relay rejected the message
          content:
            text/plain:
              schema:
                type: string
                example: "alerts: smtp auth: 535 5.7.8 authentication failed"
  /api/v1/organization-alert-settings:
    get:
      summary: Per-organization alert overrides
      operationId: getOrganizationAlertSettings
      description: |
        Overrides keyed by organization id. Organizations the operator
        never customized are absent: they are enabled and inherit the
        default recipient list.
      responses:
        "200":
          description: Overrides by organization
          content:
            application/json:
              schema:
                type: object
                properties:
                  organizations:
                    type: object
                    additionalProperties:
                      $ref: "#/components/schemas/OrgAlertSettings"
                required: [organizations]
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
    put:
      summary: Save one organization's alert override
      operationId: putOrganizationAlertSettings
      description: |
        A non-empty recipients list replaces the default one for this
        organization (it is not merged). An empty list means "inherit
        the default list".
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/OrgAlertSettings"
      responses:
        "204":
          description: Override saved
        "400":
          description: Missing organization_id, malformed body, or invalid address
          content:
            text/plain:
              schema:
                type: string
                example: 'recipient is not a valid address: "ops at example.com"'
        "500":
          description: Internal server error
          content:
            text/plain:
              schema:
                type: string
                example: internal server error
  /api/v1/chat:
    post:
      summary: Ask the AI assistant about an organization
      operationId: postChat
      description: |
        Runs one assistant turn on the OpenAI Responses API. The model
        answers from read-only tools bound to organization_id and offered
        by the caller's permissions on it (no money without
        economics.read). The body is the conversation as the browser keeps
        it; nothing is stored but a usage row (ai_chat_usage). The answer
        streams as NDJSON — one event per line: "tool" (a lookup started:
        name, label), "delta" (answer text), "sources" (labels of the data
        used), with follow_ups on "status" (label) and "suggestions" (the
        next questions to offer), then "done" (usage) or "error" (a
        message for the user).
        503 until the assistant is switched on with a key and a model
        (/api/v1/ai-settings).
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [messages]
              properties:
                messages:
                  type: array
                  description: The conversation, ending with the question. Only the last 12 are used.
                  items:
                    type: object
                    required: [role, text]
                    properties:
                      role:
                        type: string
                        enum: [user, assistant]
                      text:
                        type: string
                        description: At most 4000 characters for the question.
                context:
                  type: object
                  description: The dashboard query string (a hint for the prompt only).
                  properties:
                    view: {type: string, example: economics}
                    tab: {type: string}
                    preset: {type: string, example: month}
                    range: {type: string, example: month}
                    anchor: {type: string, example: "2026-05-01"}
                    from: {type: string, example: "2026-01"}
                    to: {type: string, example: "2026-12"}
                    operation_start: {type: string, example: "2024-08-01"}
      responses:
        "200":
          description: NDJSON event stream
          content:
            application/x-ndjson:
              schema:
                type: object
                properties:
                  type:
                    type: string
                    enum: [tool, status, delta, sources, suggestions, done, error]
                  name: {type: string}
                  label: {type: string}
                  text: {type: string}
                  suggestions:
                    type: array
                    items: {type: string}
                  sources:
                    type: array
                    items:
                      type: object
                      properties:
                        label: {type: string}
                  usage:
                    type: object
                    properties:
                      input_tokens: {type: integer}
                      output_tokens: {type: integer}
                  error: {type: string}
        "400":
          description: Missing organization_id or a malformed conversation
        "403":
          description: No grant on the organization
        "409":
          description: The user's previous turn is still running
        "429":
          description: The user's daily limit (daily_limit in /api/v1/ai-settings) is spent
        "503":
          description: The assistant is switched off or has no key or model
  /api/v1/ai-settings:
    get:
      summary: AI assistant settings
      operationId: getAISettings
      description: |
        Administrators of every organization only. The API key is never
        returned, only whether one is stored. saved is false until the
        first save (the payload then holds the defaults).
      security:
        - sessionCookie: []
      responses:
        "200":
          description: Current settings
          content:
            application/json:
              schema:
                allOf:
                  - $ref: "#/components/schemas/AISettings"
                  - type: object
                    properties:
                      api_key_configured:
                        type: boolean
                      saved:
                        type: boolean
        "403":
          description: Not an administrator of every organization
    put:
      summary: Save the AI assistant settings
      operationId: putAISettings
      description: |
        Takes effect without a restart. api_key omitted or null keeps the
        stored key; an empty string clears it. The stored key only serves
        the base_url it was saved with: changing base_url takes the key
        again.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              allOf:
                - $ref: "#/components/schemas/AISettings"
                - type: object
                  properties:
                    api_key:
                      type: string
                      nullable: true
      responses:
        "204":
          description: Settings saved
        "400":
          description: Invalid settings, or a key is required (switching on, a new base_url)
          content:
            text/plain:
              schema:
                type: string
                example: "адресу API змінено: введіть ключ ще раз, щоб він не пішов на іншу адресу"
        "403":
          description: Not an administrator of every organization
  /api/v1/ai-settings/test:
    post:
      summary: Ask the model one short question with the settings as typed
      operationId: testAISettings
      description: |
        Nothing is saved. Without api_key the stored key is used, on the
        stored base_url only.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              allOf:
                - $ref: "#/components/schemas/AISettings"
                - type: object
                  properties:
                    api_key:
                      type: string
                      nullable: true
      responses:
        "200":
          description: The model answered
          content:
            application/json:
              schema:
                type: object
                properties:
                  model: {type: string}
                  reply: {type: string}
                  usage:
                    type: object
                    properties:
                      input_tokens: {type: integer}
                      output_tokens: {type: integer}
        "400":
          description: No model, or no usable key
        "502":
          description: The API refused or did not answer; the body is its reason
          content:
            text/plain:
              schema:
                type: string
                example: "API відповіло 401: invalid_api_key Incorrect API key provided"
  /api/v1/pv-plan-settings:
    get:
      summary: Where the PV plan's upstreams are
      operationId: getPvPlanSettings
      description: |
        Administrators of every organization only. Open-Meteo serves the
        in-house model, the n8n webhook the stations whose passport is
        still on the flow. An empty address stands for the one in
        defaults. The Open-Meteo key is never returned, only whether one
        is stored.
      security:
        - sessionCookie: []
      responses:
        "200":
          description: Current settings
          content:
            application/json:
              schema:
                allOf:
                  - $ref: "#/components/schemas/PvPlanSettings"
                  - type: object
                    properties:
                      api_key_configured:
                        type: boolean
                      saved:
                        type: boolean
                      defaults:
                        $ref: "#/components/schemas/PvPlanSettings"
        "403":
          description: Not an administrator of every organization
    put:
      summary: Save where the PV plan's upstreams are
      operationId: putPvPlanSettings
      description: |
        Takes effect without a restart. api_key omitted or null keeps the
        stored Open-Meteo key; an empty string clears it. The stored key
        only serves the Open-Meteo addresses it was saved with: changing
        either takes the key again.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              allOf:
                - $ref: "#/components/schemas/PvPlanSettings"
                - type: object
                  properties:
                    api_key:
                      type: string
                      nullable: true
      responses:
        "204":
          description: Settings saved
        "400":
          description: An address is not an absolute http(s) URL without a query, or the key has to be typed again
          content:
            text/plain:
              schema:
                type: string
                example: "адресу Open-Meteo змінено: введіть ключ ще раз, щоб він не пішов на іншу адресу"
        "403":
          description: Not an administrator of every organization
  /api/v1/pv-plan-settings/test:
    post:
      summary: Ask every PV plan upstream once with the settings as typed
      operationId: testPvPlanSettings
      description: |
        Nothing is saved. Asks the Open-Meteo forecast and previous-runs
        addresses about one plane, and the n8n webhook about today of the
        first served station the flow has a code for. Without api_key the
        stored key is used, on the stored Open-Meteo addresses only.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              allOf:
                - $ref: "#/components/schemas/PvPlanSettings"
                - type: object
                  properties:
                    api_key:
                      type: string
                      nullable: true
      responses:
        "200":
          description: Every upstream's answer
          content:
            application/json:
              schema:
                type: object
                required: [forecast, previous_runs]
                properties:
                  forecast:
                    $ref: "#/components/schemas/PvPlanUpstreamCheck"
                  previous_runs:
                    $ref: "#/components/schemas/PvPlanUpstreamCheck"
                  n8n:
                    $ref: "#/components/schemas/PvPlanUpstreamCheck"
                  n8n_organization_id:
                    type: string
        "400":
          description: Invalid settings, or the stored key asked to go to another address
  /api/v1/fx-rates:
    get:
      summary: Daily exchange rates, UAH per unit
      operationId: getFxRates
      description: |
        One rate per Kyiv civil day: the ERP «apbank» rate at 12:00 of
        that date, today's refreshed hourly until then. A day without a
        rate of its own borrows the latest earlier one (else the earliest
        later one) and is marked carried. Days after today are left out.
        The economics page converts CAPEX by these; the economics routes
        themselves take ?currency=.
      security:
        - sessionCookie: []
      parameters:
        - name: currency
          in: query
          required: true
          schema:
            type: string
            enum: [USD, EUR]
        - name: from
          in: query
          required: true
          schema:
            type: string
            format: date
        - name: to
          in: query
          required: true
          description: At most 5 years after from.
          schema:
            type: string
            format: date
      responses:
        "200":
          description: Rates by day
          content:
            application/json:
              schema:
                type: object
                required: [currency, days]
                properties:
                  currency:
                    type: string
                    example: USD
                  days:
                    type: array
                    items:
                      type: object
                      required: [date, uah_per_unit]
                      properties:
                        date:
                          type: string
                          format: date
                        uah_per_unit:
                          type: number
                          example: 41.52
                        carried:
                          type: boolean
        "400":
          description: Unknown currency or a bad range
        "503":
          description: No rate of this currency is stored yet
  /api/v1/fx-settings:
    get:
      summary: Where the exchange rates come from
      operationId: getFxSettings
      description: |
        Administrators of every organization only. An empty url stands
        for default_url. The password is never returned, only whether one
        is stored. coverage tells how far each currency's rates reach,
        sync how the background sync last went.
      security:
        - sessionCookie: []
      responses:
        "200":
          description: Current settings and the state of the rates
          content:
            application/json:
              schema:
                allOf:
                  - $ref: "#/components/schemas/FxSettings"
                  - type: object
                    properties:
                      password_configured:
                        type: boolean
                      saved:
                        type: boolean
                      default_url:
                        type: string
                      first_day:
                        type: string
                        format: date
                        description: The earliest day the sync keeps rates for
                      coverage:
                        type: array
                        items:
                          type: object
                          properties:
                            currency:
                              type: string
                            first_day:
                              type: string
                            last_day:
                              type: string
                            days:
                              type: integer
                            missing_days:
                              type: integer
                            last_fetched:
                              type: string
                      sync:
                        type: object
                        properties:
                          configured:
                            type: boolean
                          last_attempt:
                            type: string
                            format: date-time
                          last_success:
                            type: string
                            format: date-time
                          last_error:
                            type: string
        "403":
          description: Not an administrator of every organization
        "503":
          description: Exchange rates not configured in this process
    put:
      summary: Save where the exchange rates come from
      operationId: putFxSettings
      description: |
        Takes effect without a restart and wakes the sync. password
        omitted or null keeps the stored one; an empty string clears it.
        The stored password only goes to the address it was saved with:
        changing the address takes the password again.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              allOf:
                - $ref: "#/components/schemas/FxSettings"
                - type: object
                  properties:
                    password:
                      type: string
                      nullable: true
      responses:
        "204":
          description: Settings saved
        "400":
          description: The address is not an absolute http(s) URL without a query, or the password has to be typed again
          content:
            text/plain:
              schema:
                type: string
                example: "адресу сервісу змінено: введіть пароль ще раз, щоб він не пішов на іншу адресу"
        "403":
          description: Not an administrator of every organization
  /api/v1/fx-settings/test:
    post:
      summary: Ask the ERP rates service for today's rates with the settings as typed
      operationId: testFxSettings
      description: |
        Nothing is saved. Without password the stored one is used, at the
        stored address only.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              allOf:
                - $ref: "#/components/schemas/FxSettings"
                - type: object
                  properties:
                    password:
                      type: string
                      nullable: true
      responses:
        "200":
          description: The service's answer; ok is false with error in plain words when it failed
          content:
            application/json:
              schema:
                type: object
                required: [ok, at]
                properties:
                  ok:
                    type: boolean
                  at:
                    type: string
                    format: date-time
                  rates:
                    type: object
                    additionalProperties:
                      type: number
                    example: {USD: 41.52, EUR: 48.1}
                  error:
                    type: string
                    example: Невірний логін або пароль
        "400":
          description: Invalid settings, no login or password, or the stored password asked to go to another address
  /api/v1/outage-account:
    get:
      summary: A station's e-svitlo cabinet, its last read and its next outages
      operationId: getOutageAccount
      description: |
        The station passport's «Відключення e-svitlo». The password is never
        returned, only whether one is stored. upcoming lists the stored
        outages of the next 48 hours.
      security:
        - sessionCookie: []
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      responses:
        "200":
          description: The account (saved=false when the station has none)
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/OutageAccount"
        "503":
          description: Outages not configured in this process
    put:
      summary: Save a station's e-svitlo cabinet
      operationId: putOutageAccount
      description: |
        The station's administrators only. password omitted or null keeps
        the stored one, for the same cabinet and login only; an empty
        string clears it. An empty login takes the station off the hourly
        read, and the outages already read stay. A save wakes the read.
      security:
        - sessionCookie: []
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/OutageAccountRequest"
      responses:
        "200":
          description: The account as saved
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/OutageAccount"
        "400":
          description: Unknown cabinet, no login, bad EIC, or the stored password asked to go with another login
  /api/v1/outage-account/test:
    post:
      summary: Sign in to a station's cabinet and read its outages
      operationId: testOutageAccount
      description: |
        The station's administrators only. Uses the account in the body,
        not necessarily saved; without a password, the stored one, for the
        cabinet and login it was saved with only.
      security:
        - sessionCookie: []
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/OutageAccountRequest"
      responses:
        "200":
          description: The outcome; ok=false with error when the cabinet refused or failed
          content:
            application/json:
              schema:
                type: object
                required: [ok, at, signed_in, outages]
                properties:
                  ok:
                    type: boolean
                  at:
                    type: string
                    format: date-time
                  signed_in:
                    type: boolean
                  accounts:
                    type: array
                    items:
                      type: string
                    description: The legal accounts (a=) the cabinet holds
                  outages:
                    type: array
                    items:
                      $ref: "#/components/schemas/OutageInterval"
                  error:
                    type: string
                    example: Невірний логін або пароль
        "400":
          description: Unknown cabinet, no login, bad EIC, or no password
  /api/v1/crm-outage-settings:
    get:
      summary: The daily outage reports to the CRM, with the switch, the address and every site's latest day
      operationId: getCrmOutageSettings
      description: |
        Administrators of every organization only. Every site reports once
        a day when its Encombi's mains breakers opened and closed
        (powerOff / powerOn, UTC); the CRM takes one report per site and
        Kyiv day. An empty url stands for default_url. sites lists every
        passport with its newest day of the ledger.
      security:
        - sessionCookie: []
      responses:
        "200":
          description: The settings, the sync state and the sites
          content:
            application/json:
              schema:
                type: object
                properties:
                  enabled:
                    type: boolean
                  url:
                    type: string
                  origin:
                    type: string
                    description: Sent as the Origin header of every report; empty sends none
                  saved:
                    type: boolean
                  default_url:
                    type: string
                  sync:
                    type: object
                    properties:
                      enabled:
                        type: boolean
                      last_attempt:
                        type: string
                        format: date-time
                      last_success:
                        type: string
                        format: date-time
                      last_error:
                        type: string
                  sites:
                    type: array
                    items:
                      type: object
                      properties:
                        organization_id:
                          type: string
                        edrpou:
                          type: string
                        sender_id:
                          type: string
                        ready:
                          type: boolean
                          description: Both the ЄДРПОУ and the sender id are filled in
                        last:
                          $ref: "#/components/schemas/CrmOutageReport"
        "403":
          description: Not an administrator of every organization
        "503":
          description: CRM reports not configured in this process
    put:
      summary: Switch the CRM reports on or off and set the address
      operationId: putCrmOutageSettings
      description: Takes effect without a restart and wakes the sync. Answers with the settings as saved.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              required: [enabled]
              properties:
                enabled:
                  type: boolean
                url:
                  type: string
                  description: An absolute http(s) address; empty means the default
                origin:
                  type: string
                  description: The Origin header the CRM's gateway allows (scheme and host, no path); empty sends none
                  example: https://sestelemetry.agroprosperis.com
      responses:
        "200":
          description: The settings as saved
        "400":
          description: The address is not an absolute http(s) URL, or the Origin is not a scheme and a host
        "403":
          description: Not an administrator of every organization
  /api/v1/crm-outage-settings/preview:
    post:
      summary: A site's report of a Kyiv day as it would go out
      operationId: previewCrmOutage
      description: |
        Posts nothing. body is empty for a day without a single reading,
        which is never sent. ap_events in the body is a string that holds
        a JSON array.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/CrmOutageDay"
      responses:
        "200":
          description: The computed day
          content:
            application/json:
              schema:
                type: object
                properties:
                  organization_id:
                    type: string
                  date:
                    type: string
                    format: date
                  ready:
                    type: boolean
                  has_data:
                    type: boolean
                  coverage_pct:
                    type: number
                  event_count:
                    type: integer
                  body:
                    $ref: "#/components/schemas/CrmOutageBody"
                  existing:
                    $ref: "#/components/schemas/CrmOutageReport"
                  signal:
                    type: string
                    enum: [voltage, breakers]
                    description: What the day is read from - the incomers voltage relays or the mains breakers
        "400":
          description: A bad date
        "403":
          description: Not an administrator of every organization
  /api/v1/crm-outage-settings/send:
    post:
      summary: Post a closed Kyiv day of a site to the CRM now
      operationId: sendCrmOutage
      description: |
        Posts even a body the CRM already took, and with the reports
        switched off, so the integration can be tried first. A day
        without a single reading is recorded as no_data and not posted.
        The answer is the ledger's row, with the body that went out.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/CrmOutageDay"
      responses:
        "200":
          description: How the day stands after the post
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/CrmOutageReport"
        "400":
          description: A bad date, a day that has not ended, or a passport without the ЄДРПОУ or the sender id
        "403":
          description: Not an administrator of every organization
  /api/v1/crm-outage-site:
    get:
      summary: A site's CRM passport and its latest days
      operationId: getCrmOutageSite
      security:
        - sessionCookie: []
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      responses:
        "200":
          description: The ЄДРПОУ, the sender id, whether reports are on, and the latest 7 days
          content:
            application/json:
              schema:
                type: object
                properties:
                  organization_id:
                    type: string
                  edrpou:
                    type: string
                  sender_id:
                    type: string
                  ready:
                    type: boolean
                  saved:
                    type: boolean
                  enabled:
                    type: boolean
                  recent:
                    type: array
                    items:
                      $ref: "#/components/schemas/CrmOutageReport"
                  grid_voltage_mask:
                    type: integer
                    description: The bits of encombi_di_bits that are the incomers voltage relays (0xC0 on ze and ab); 0 reads the mains breakers
                  signal:
                    type: string
                    enum: [voltage, breakers]
        "503":
          description: CRM reports not configured in this process
    put:
      summary: Set a site's ЄДРПОУ and sender id
      operationId: putCrmOutageSite
      description: |
        The site's administrators only. A cleared field stays empty and
        takes the site off the reports. Wakes the sync.
      security:
        - sessionCookie: []
      parameters:
        - $ref: "#/components/parameters/CSRFHeader"
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                edrpou:
                  type: string
                  description: 8 digits, or 10 for a sole trader; empty clears it
                sender_id:
                  type: string
                  maxLength: 100
                  description: Any string the CRM can tell the author of the data by
                grid_voltage_mask:
                  type: integer
                  minimum: 0
                  maximum: 65535
                  description: The incomers voltage relays in encombi_di_bits; 0 reads the breakers; absent keeps the site's
      responses:
        "200":
          description: The passport as saved
        "400":
          description: A malformed ЄДРПОУ or a sender id over 100 characters
  /api/v1/outages:
    get:
      summary: Planned grid outages overlapping a range of Kyiv days
      operationId: getOutages
      description: Both days included, at most 3 days apart.
      security:
        - sessionCookie: []
      parameters:
        - name: organization_id
          in: query
          required: true
          schema:
            type: string
        - name: from
          in: query
          required: true
          schema:
            type: string
            format: date
        - name: to
          in: query
          required: true
          schema:
            type: string
            format: date
      responses:
        "200":
          description: Intervals in time order
          content:
            application/json:
              schema:
                type: object
                required: [organization_id, from, to, intervals]
                properties:
                  organization_id:
                    type: string
                  from:
                    type: string
                    format: date
                  to:
                    type: string
                    format: date
                  intervals:
                    type: array
                    items:
                      $ref: "#/components/schemas/OutageInterval"
                  read:
                    type: object
                    description: The station's last read; the intervals are as of succeeded_at while later attempts fail
                    properties:
                      attempted_at:
                        type: string
                        format: date-time
                      succeeded_at:
                        type: string
                        format: date-time
                      error:
                        type: string
        "400":
          description: Missing organization_id, bad dates or a range over 3 days
components:
  securitySchemes:
    sessionCookie:
      type: apiKey
      in: cookie
      name: ses_session
  parameters:
    CSRFHeader:
      name: X-Requested-With
      in: header
      required: true
      schema:
        type: string
        example: fetch
  schemas:
    Grant:
      type: object
      required: [role]
      properties:
        role:
          type: string
          enum: [admin, economist, engineer, control_engineer, ceo, investor, energy_operator, load_planner]
        organization_id:
          type: string
          nullable: true
          description: null grants the role on every organization.
    AuthMe:
      type: object
      properties:
        user:
          type: object
          properties:
            id:
              type: integer
            email:
              type: string
            name:
              type: string
        global_admin:
          type: boolean
        must_change_password:
          type: boolean
          description: The account may do nothing but change its password.
        ai_chat:
          type: boolean
          description: The AI assistant is switched on with a key and a model (POST /api/v1/chat).
        grants:
          type: array
          items:
            $ref: "#/components/schemas/Grant"
        organizations:
          type: array
          items:
            type: object
            properties:
              id:
                type: string
              name:
                type: string
              permissions:
                type: array
                items:
                  type: string
                  enum: [analytics.day, analytics.full, economics.read, economics.write, control.monitor, control, control.write, technical.write, service]
    AISettings:
      type: object
      properties:
        enabled:
          type: boolean
        model:
          type: string
          description: Responses API model id; it has to support function calling.
        base_url:
          type: string
          description: Compatible gateway; empty means https://api.openai.com.
        reasoning_effort:
          type: string
          enum: ["", minimal, low, medium, high]
          description: For reasoning models only; others reject it.
        daily_limit:
          type: integer
          minimum: 1
          maximum: 10000
          description: Turns per user per Kyiv day (default 100).
        follow_ups:
          type: boolean
          description: Offer the next questions under every answer (one more short model request per turn; on by default).
    PvPlanSettings:
      type: object
      properties:
        forecast_url:
          type: string
          description: Open-Meteo live forecast; empty means https://api.open-meteo.com/v1/forecast.
        previous_runs_url:
          type: string
          description: Open-Meteo previous runs (day-ahead history); empty means https://previous-runs-api.open-meteo.com/v1/forecast.
        n8n_webhook_url:
          type: string
          description: The n8n forecast flow's webhook; empty means the flow the console was built against.
    PvPlanUpstreamCheck:
      type: object
      required: [ok, hours]
      properties:
        ok:
          type: boolean
        hours:
          type: integer
          description: Hours with data that came back.
        error:
          type: string
          description: Why the upstream failed, for the administrator.
    OutageInterval:
      type: object
      required: [start, end, kind]
      properties:
        start:
          type: string
          format: date-time
        end:
          type: string
          format: date-time
        kind:
          type: string
          enum: [schedule, other]
          description: schedule is the hourly outage schedule; other is planned work or an accident
        eic:
          type: string
          description: The metering point the cabinet named, when it named one
    OutageAccount:
      type: object
      properties:
        organization_id:
          type: string
        host:
          type: string
          example: vn.e-svitlo.com.ua
        login:
          type: string
        eic:
          type: string
          description: The station's metering point; without it no outages are read
        password_configured:
          type: boolean
        saved:
          type: boolean
        read:
          type: object
          properties:
            attempted_at:
              type: string
              format: date-time
            succeeded_at:
              type: string
              format: date-time
            error:
              type: string
        operators:
          type: array
          items:
            type: object
            properties:
              host:
                type: string
              name:
                type: string
        upcoming:
          type: array
          items:
            $ref: "#/components/schemas/OutageInterval"
    OutageAccountRequest:
      type: object
      required: [host, login, eic]
      properties:
        host:
          type: string
        login:
          type: string
        eic:
          type: string
          description: Required when login is set; each metering point has its own schedule
        password:
          type: string
          nullable: true
          description: Omitted or null keeps the stored one; an empty string clears it
    CrmOutageDay:
      type: object
      required: [organization_id, date]
      properties:
        organization_id:
          type: string
        date:
          type: string
          format: date
          description: A Kyiv civil day, YYYY-MM-DD
    CrmOutageBody:
      type: object
      description: What the CRM takes, one site's day
      properties:
        ap_date:
          type: string
          format: date
        ap_edrpou:
          type: string
        ap_senderid:
          type: string
          maxLength: 100
        ap_events:
          type: string
          description: A string that holds a JSON array of {type, date}; type is powerOff or powerOn, date is UTC. "[]" for a day with readings and no outage.
          example: '[{"type":"powerOff","date":"2026-12-08T10:01:00Z"},{"type":"powerOn","date":"2026-12-08T12:03:00Z"}]'
    CrmOutageReport:
      type: object
      description: One site's day in the ledger
      properties:
        organization_id:
          type: string
        date:
          type: string
          format: date
        status:
          type: string
          enum: [sent, failed, rejected, no_data]
          description: sent - the CRM took it; failed - no answer or 5xx, retried; rejected - the CRM refused it (4xx), retried only when the body changes; no_data - no reading in the day
        event_count:
          type: integer
        coverage_pct:
          type: number
          description: The share of the day a fresh reading covered
        http_status:
          type: integer
        error_code:
          type: string
          example: "0x80044331"
        error_message:
          type: string
        checked_at:
          type: string
          format: date-time
        attempted_at:
          type: string
          format: date-time
        sent_at:
          type: string
          format: date-time
        body:
          $ref: "#/components/schemas/CrmOutageBody"
        signal:
          type: string
          enum: [voltage, breakers]
          description: What the day was read from
    FxSettings:
      type: object
      properties:
        url:
          type: string
          description: The ERP «apbank» rates service, without a query; empty means https://web1c.agroprosperis.com/APGroup/hs/ExchangeRates/apbank.
        username:
          type: string
          description: The ERP account (HTTP Basic).
    User:
      type: object
      properties:
        id:
          type: integer
        email:
          type: string
        name:
          type: string
        disabled:
          type: boolean
        auth_provider:
          type: string
          example: local
        must_change_password:
          type: boolean
          description: Still on a temporary password; set at the next sign-in.
        grants:
          type: array
          items:
            $ref: "#/components/schemas/Grant"
        last_seen_at:
          type: string
          format: date-time
          nullable: true
          description: Most recent authenticated activity, or null if the user has never signed in.
        created_at:
          type: string
          format: date-time
        phone:
          type: string
          description: The number the user gave for the Telegram bot (E.164), or empty.
        telegram_linked:
          type: boolean
          description: A Telegram account has shared this number with the bot.
    AuthPhone:
      type: object
      properties:
        phone:
          type: string
          example: "+380501234567"
        telegram_linked:
          type: boolean
    TelegramSettings:
      type: object
      properties:
        enabled:
          type: boolean
          description: The bot answers. Off by default.
        allow_user_ids:
          type: array
          description: When not empty, only these user ids may use the bot (a pilot).
          items:
            type: integer
        bot_username:
          type: string
          description: The bot the stored token belongs to; empty without a token.
        bot_token_configured:
          type: boolean
          description: A token is stored. The token itself is never returned.
    DashboardMetric:
      type: object
      properties:
        key:
          type: string
          example: active_pv_power_kw
        label:
          type: string
          example: Active PV Power
        unit:
          type: string
          example: kW
      required: [key, label, unit]
    DashboardConfig:
      type: object
      properties:
        cards:
          type: array
          items:
            $ref: "#/components/schemas/DashboardMetric"
        power_chart:
          type: array
          items:
            $ref: "#/components/schemas/DashboardMetric"
        energy_chart:
          type: array
          items:
            $ref: "#/components/schemas/DashboardMetric"
      required: [cards, power_chart, energy_chart]
    LocationInfo:
      type: object
      properties:
        latitude:
          type: number
          format: double
          example: 49.0191004
        longitude:
          type: number
          format: double
          example: 28.1260144
        city:
          type: string
          example: Жмеринка
      required: [latitude, longitude, city]
    OrganizationInfo:
      type: object
      properties:
        id:
          type: string
          example: ze
        name:
          type: string
          example: ZE
        location:
          $ref: "#/components/schemas/LocationInfo"
      required: [id]
    OrganizationsResponse:
      type: object
      properties:
        organizations:
          type: array
          items:
            $ref: "#/components/schemas/OrganizationInfo"
        groups:
          type: array
          description: >-
            Economic groups: one object of the economics routes made of
            several organizations (de-all = de + de1 from 2026-09-24).
            Listed when the caller covers every member; the economics
            routes accept the group's id as organization_id.
          items:
            type: object
            properties:
              id:
                type: string
                example: de-all
              name:
                type: string
              members:
                type: array
                items:
                  type: string
                example: [de, de1]
      required: [organizations]
    CurrentMetric:
      type: object
      properties:
        metric_key:
          type: string
          example: soc_percent
        value:
          type: number
          format: double
          example: 86.5
        time:
          type: string
          format: date-time
          example: "2026-04-29T18:00:00Z"
        labels:
          type: object
          additionalProperties:
            type: string
      required: [metric_key, value, time]
    CurrentResponse:
      type: object
      properties:
        organization_id:
          type: string
          example: demo-org
        metrics:
          type: object
          additionalProperties:
            $ref: "#/components/schemas/CurrentMetric"
      required: [organization_id, metrics]
    TimeseriesPoint:
      type: object
      properties:
        time:
          type: string
          format: date-time
          example: "2026-04-29T18:00:00Z"
        metric_key:
          type: string
          example: load_power_kw
        value:
          type: number
          format: double
          example: 12.45
      required: [time, metric_key, value]
    TimeseriesResponse:
      type: object
      properties:
        organization_id:
          type: string
          example: demo-org
        metric_keys:
          type: array
          items:
            type: string
          example: [active_pv_power_kw, load_power_kw]
        bucket:
          type: string
          example: 15 minutes
        from:
          type: string
          format: date-time
        to:
          type: string
          format: date-time
        points:
          type: array
          items:
            $ref: "#/components/schemas/TimeseriesPoint"
      required: [organization_id, metric_keys, bucket, from, to, points]
    DAMPrice:
      type: object
      properties:
        delivery_date:
          type: string
          format: date-time
          example: "2026-05-01T00:00:00Z"
        hour:
          type: integer
          minimum: 1
          maximum: 24
          example: 14
        zone:
          type: integer
          example: 2
        price_uah_per_mwh:
          type: number
          format: double
          nullable: true
          example: 5600.00
        sale_volume_mwh:
          type: number
          format: double
          nullable: true
          example: 3396.3
        purchase_volume_mwh:
          type: number
          format: double
          nullable: true
          example: 3396.3
        declared_sale_volume_mwh:
          type: number
          format: double
          nullable: true
        declared_purchase_volume_mwh:
          type: number
          format: double
          nullable: true
      required: [delivery_date, hour, zone]
    DAMPricesResponse:
      type: object
      properties:
        zone:
          type: integer
          example: 2
        from:
          type: string
          format: date-time
        to:
          type: string
          format: date-time
        prices:
          type: array
          items:
            $ref: "#/components/schemas/DAMPrice"
      required: [zone, from, to, prices]
    WeatherForecastHour:
      type: object
      properties:
        hour:
          type: string
          format: date-time
        temperature_2m_c:
          type: number
          format: double
          nullable: true
        cloud_cover_pct:
          type: number
          format: double
          nullable: true
        is_day:
          type: boolean
          nullable: true
        shortwave_wm2:
          type: number
          format: double
          nullable: true
        direct_wm2:
          type: number
          format: double
          nullable: true
        diffuse_wm2:
          type: number
          format: double
          nullable: true
        gti_instant_wm2:
          type: number
          format: double
          nullable: true
        fetched_at:
          type: string
          format: date-time
      required: [hour, fetched_at]
    WeatherForecastDay:
      type: object
      properties:
        day:
          type: string
          format: date
        sunrise:
          type: string
          format: date-time
          nullable: true
        sunset:
          type: string
          format: date-time
          nullable: true
        daylight_duration_s:
          type: number
          format: double
          nullable: true
        sunshine_duration_s:
          type: number
          format: double
          nullable: true
        shortwave_radiation_sum:
          type: number
          format: double
          nullable: true
        fetched_at:
          type: string
          format: date-time
      required: [day, fetched_at]
    WeatherForecastResponse:
      type: object
      properties:
        organization_id:
          type: string
        from:
          type: string
          format: date-time
        to:
          type: string
          format: date-time
        hourly:
          type: array
          items:
            $ref: "#/components/schemas/WeatherForecastHour"
        daily:
          type: array
          items:
            $ref: "#/components/schemas/WeatherForecastDay"
      required: [organization_id, from, to, hourly, daily]
    EnergyFlowHourlyRow:
      type: object
      properties:
        hour:
          type: integer
          minimum: 0
          maximum: 23
          example: 14
        from:
          type: string
          format: date-time
        to:
          type: string
          format: date-time
        pv_to_ess_kwh:
          type: number
          format: double
        grid_to_ess_kwh:
          type: number
          format: double
        ess_to_load_kwh:
          type: number
          format: double
        ess_to_grid_kwh:
          type: number
          format: double
        ess_charged_kwh:
          type: number
          format: double
        ess_discharged_kwh:
          type: number
          format: double
        skipped_intervals:
          type: integer
          example: 0
        warnings:
          type: array
          items:
            type: string
        gen:
          $ref: "#/components/schemas/EnergyFlowGenHour"
      required:
        - hour
        - from
        - to
        - pv_to_ess_kwh
        - grid_to_ess_kwh
        - ess_to_load_kwh
        - ess_to_grid_kwh
        - ess_charged_kwh
        - ess_discharged_kwh
        - skipped_intervals
    EnergyFlowGenHour:
      type: object
      description: |
        The generator-aware view of an hour, present when it has
        generator data. gen_kwh is the generator meter's delta (the
        power integral when estimated); the flows are the generator-aware
        allocation; *_offgrid / *_island are the parts without the grid;
        minutes counts the hour by supply mode (grid, generator, island,
        blackout, transition, unknown).
      properties:
        gen_kwh: {type: number, format: double}
        estimated: {type: boolean}
        gen_to_load_kwh: {type: number, format: double}
        gen_to_ess_kwh: {type: number, format: double}
        pv_to_ess_kwh: {type: number, format: double}
        grid_to_ess_kwh: {type: number, format: double}
        ess_to_load_kwh: {type: number, format: double}
        ess_to_grid_kwh: {type: number, format: double}
        ess_charged_kwh: {type: number, format: double}
        ess_discharged_kwh: {type: number, format: double}
        load_offgrid_kwh: {type: number, format: double}
        pv_to_load_offgrid_kwh: {type: number, format: double}
        ess_to_load_offgrid_kwh: {type: number, format: double}
        pv_to_ess_offgrid_kwh: {type: number, format: double}
        pv_to_load_island_kwh: {type: number, format: double}
        ess_to_load_island_kwh: {type: number, format: double}
        offgrid_import_kwh: {type: number, format: double}
        offgrid_export_kwh: {type: number, format: double}
        minutes:
          type: object
          additionalProperties:
            type: integer
      required: [gen_kwh, gen_to_load_kwh, gen_to_ess_kwh, minutes]
    GeneratorPassport:
      type: object
      properties:
        organization_id:
          type: string
          example: ke
        has_generator:
          type: boolean
        device_host:
          type: string
          example: 10.24.40.239
        last_sample_at:
          type: string
          format: date-time
          description: Newest Encombi sample; older than 30 s means no link.
        rated_kw:
          type: number
          format: double
          description: Last non-zero gen_rated_online_kw (reported only while running).
        meter_kwh:
          type: number
          format: double
        meter_at:
          type: string
          format: date-time
        meter_alive:
          type: boolean
        sw_version:
          type: number
          format: double
        last_run_at:
          type: string
          format: date-time
          description: Last moment the generator gave more than 5 kW.
      required: [organization_id, has_generator]
    EnergyFlowHourlyResponse:
      type: object
      properties:
        organization_id:
          type: string
          example: ze
        date:
          type: string
          format: date
          example: "2026-05-09"
        tz:
          type: string
          example: Europe/Kyiv
        hours:
          type: array
          minItems: 24
          maxItems: 24
          items:
            $ref: "#/components/schemas/EnergyFlowHourlyRow"
      required: [organization_id, date, tz, hours]
    PvPlanSummaryResponse:
      type: object
      properties:
        organization_id:
          type: string
          example: ab
        supported:
          type: boolean
          description: >
            False when the forecast flow has no site code for this
            organization; every other field is then zero and clients
            should hide the plan-vs-actual comparison entirely.
          example: true
        planned_kwh:
          type: number
          format: double
          description: Sum of the per-day forecasts that exist in range.
          example: 61234.5
        days_covered:
          type: integer
          description: Days in range that carry a forecast.
          example: 27
        days_expected:
          type: integer
          description: >
            Days in range, with the window's end clamped to today.
          example: 27
        from_day:
          type: string
          format: date
          example: "2026-08-01"
        to_day:
          type: string
          format: date
          description: Clamped to today.
          example: "2026-08-27"
        whole_elevator_from:
          type: string
          format: date
          description: >
            Set when the period reaches the day from which the site's
            forecast code covers the whole elevator rather than the site
            (de = Дубовʼязівський Т2 from 2026-09-24): the plan from that
            day on is the whole elevator's, not the site's.
          example: "2026-09-24"
        source:
          type: string
          enum: [n8n, model]
          description: Which source the station passport selects.
      required: [organization_id, supported, planned_kwh, days_covered, days_expected]
    PvForecastResponse:
      type: object
      properties:
        organization_id:
          type: string
        date:
          type: string
          format: date
        source:
          type: string
          enum: [n8n, model]
        supported:
          type: boolean
        planned_kwh:
          type: number
          format: double
        hours:
          type: array
          items:
            type: object
            properties:
              hour:
                type: integer
                minimum: 0
                maximum: 23
                description: Local hour start.
              planned_kwh:
                type: number
                format: double
                description: The hour's kWh, equal to its average kW.
        whole_elevator:
          type: boolean
        computed_at:
          type: string
          format: date-time
      required: [organization_id, date, source, supported, planned_kwh, hours]
    PvOrientation:
      type: object
      properties:
        idx:
          type: integer
          minimum: 1
        tilt_deg:
          type: number
          minimum: 0
          maximum: 90
        azimuth_deg:
          type: number
          minimum: -180
          maximum: 180
          description: 0 = south, -90 = east, 90 = west, 180 = north (Open-Meteo).
        modules_count:
          type: integer
          minimum: 1
        module_power_w:
          type: number
        enabled:
          type: boolean
        note:
          type: string
      required: [idx, tilt_deg, azimuth_deg, modules_count, module_power_w, enabled]
    PvStation:
      type: object
      properties:
        organization_id:
          type: string
        source:
          type: string
          enum: [n8n, model]
        latitude:
          type: number
          nullable: true
          description: Null falls back to the organization's config.yaml location.
        longitude:
          type: number
          nullable: true
        pac_limit_kw:
          type: number
        gamma_pct_per_c:
          type: number
          maximum: 0
        whole_elevator_from:
          type: string
          format: date
        orientations:
          type: array
          items:
            $ref: "#/components/schemas/PvOrientation"
        updated_at:
          type: string
          format: date-time
        updated_by:
          type: string
        history_backfilled_at:
          type: string
          format: date-time
      required: [source, pac_limit_kw, gamma_pct_per_c, orientations]
    PvPlanHistoryStatus:
      type: object
      properties:
        running:
          type: boolean
        from:
          type: string
          format: date
        to:
          type: string
          format: date
        done:
          type: integer
          description: Archive requests finished.
        total:
          type: integer
        days:
          type: integer
          description: Days written by a finished rebuild.
        error:
          type: string
        started_at:
          type: string
          format: date-time
        finished_at:
          type: string
          format: date-time
    PvStationResponse:
      type: object
      properties:
        organization_id:
          type: string
        station:
          allOf:
            - $ref: "#/components/schemas/PvStation"
          nullable: true
        defaults:
          type: object
          properties:
            latitude:
              type: number
            longitude:
              type: number
        pdc_total_kwp:
          type: number
        n8n_available:
          type: boolean
        today:
          type: object
          properties:
            date:
              type: string
              format: date
            model_kwh:
              type: number
            n8n_kwh:
              type: number
        history_job:
          $ref: "#/components/schemas/PvPlanHistoryStatus"
    UzePlanHour:
      type: object
      properties:
        hour:
          type: integer
          minimum: 0
          maximum: 23
        recommended_ess_kw:
          type: number
          format: double
          description: >
            Average ESS power over the hour, signed like
            active_ess_power_kw: positive = discharge, negative = charge.
          example: -180.5
        soc_pct:
          type: number
          format: double
          minimum: 0
          maximum: 100
          description: Modelled state of charge at the END of the hour.
        ess_to_load_kwh:
          type: number
          format: double
        ess_to_grid_kwh:
          type: number
          format: double
        pv_to_ess_kwh:
          type: number
          format: double
        grid_to_ess_kwh:
          type: number
          format: double
        effect_uah:
          type: number
          format: double
          description: >
            This hour's contribution to the day's optimum: discharge value
            less grid-charge cost, less the export forgone by storing PV,
            less degradation.
        action:
          type: string
          enum: [charge, discharge, hold]
        reason_code:
          type: string
          enum:
            - DISCHARGE_PEAK_IMPORT
            - DISCHARGE_TO_GRID
            - CHARGE_PV_SURPLUS
            - CHARGE_GRID_CHEAP
            - HOLD_FOR_FUTURE_PEAK
            - HOLD_LOW_PRICE
            - NO_PRICE
        reason_text:
          type: string
          description: Operator-facing explanation (Ukrainian).
        recommended_load_kw:
          type: number
          format: double
          nullable: true
          description: >
            Recommended elevator consumption for the hour (kW == kWh over
            the hourly bucket). The day's actual energy redistributed into
            PV-surplus and cheap РДН hours: the minimum observed hourly
            load stays in every hour, no hour exceeds the day's maximum
            observed hourly load, and the daily total is conserved. Null
            for hours without telemetry.
        rdn_uah_per_kwh:
          type: number
          format: double
          nullable: true
      required: [hour, recommended_ess_kw, soc_pct, action, reason_code]
    UzePlanTotals:
      type: object
      description: |
        The day's optimum-vs-fact headline plus the waterfall legs behind
        the optimum. reserve_uah = max(0, optimum - fact);
        captured_share = fact / optimum (may be negative when the
        realised dispatch lost money).
      properties:
        optimum_uah:
          type: number
          format: double
        fact_uah:
          type: number
          format: double
        reserve_uah:
          type: number
          format: double
        captured_share:
          type: number
          format: double
        charge_pv_kwh:
          type: number
          format: double
        charge_grid_kwh:
          type: number
          format: double
        discharge_kwh:
          type: number
          format: double
        export_val_uah:
          type: number
          format: double
        load_val_uah:
          type: number
          format: double
        charge_pv_cost_uah:
          type: number
          format: double
        grid_cost_uah:
          type: number
          format: double
        degradation_uah:
          type: number
          format: double
    UzePlanResponse:
      type: object
      properties:
        organization_id:
          type: string
          example: ze
        date:
          type: string
          format: date
          example: "2026-05-09"
        tz:
          type: string
          example: Europe/Kyiv
        available:
          type: boolean
          description: >
            False when the day has no usable telemetry or the SOC window
            is degenerate; hours is then empty.
        soc_start_pct:
          type: number
          format: double
          description: Modelled state of charge before hour 0.
        capacity_kwh:
          type: number
          format: double
          description: Usable ESS capacity (the 10-90% SOC window).
        power_kw:
          type: number
          format: double
        hours:
          type: array
          maxItems: 24
          items:
            $ref: "#/components/schemas/UzePlanHour"
        totals:
          $ref: "#/components/schemas/UzePlanTotals"
        warnings:
          type: array
          description: >
            Data-quality flags, e.g. NO_RDN, PARTIAL_RDN:3, NO_SOC,
            TELEMETRY_ANOMALY:2.
          items:
            type: string
      required: [organization_id, date, tz, available, hours, totals]
    OrgTariffs:
      type: object
      description: |
        Per-organization tariff settings persisted by the economics
        dashboard. Numeric fields are UAH/kWh except export_discount
        and vat_rate (unitless 0..1 fractions). Field shape mirrors
        the React Tariffs type (snake_case on the wire).
      properties:
        distribution_uah_per_kwh:
          type: number
          format: double
          minimum: 0
        transmission_uah_per_kwh:
          type: number
          format: double
          minimum: 0
        supplier_margin_uah_per_kwh:
          type: number
          format: double
          description: >
            Supplier per-kWh margin added to the import price (used when
            supplier_margin_mode is "abs"). May be negative (discount).
        supplier_margin_mode:
          type: string
          enum: ["abs", "pct"]
          description: >
            How the supplier margin is applied: "abs" (flat UAH/kWh, the
            default) or "pct" (percent of the RDN market price).
        supplier_margin_pct:
          type: number
          format: double
          description: >
            Supplier margin as a percent of the RDN price (used when
            supplier_margin_mode is "pct"). May be negative (discount).
        other_fees_uah_per_kwh:
          type: number
          format: double
          minimum: 0
        export_discount:
          type: number
          format: double
          minimum: 0
          maximum: 1
        degradation_uah_per_kwh:
          type: number
          format: double
          minimum: 0
        include_vat:
          type: boolean
        vat_rate:
          type: number
          format: double
          minimum: 0
          maximum: 1
        ess_capacity_kwh:
          type: number
          format: double
          exclusiveMinimum: 0
        ess_power_limit_kw:
          type: number
          format: double
          minimum: 0
          description: >
            Per-object nominal charge/discharge power ceiling (kW) for the
            УЗЕ anomaly filter. 0 (or omitted) derives a ~1C fallback.
        roundtrip_efficiency:
          type: number
          format: double
          minimum: 0
          maximum: 1
          description: >
            Per-object ESS round-trip efficiency (0..1). 0 (or omitted)
            keeps the empirical throughput-derived estimate.
        capex_uah:
          type: number
          format: double
          minimum: 0
          description: >
            One-time project capital expenditure (UAH). Display-only
            metadata for the payback/ROI panel; 0 (or omitted) hides it.
        planned_payback_months:
          type: number
          format: double
          minimum: 0
          description: >
            Business-plan payback period (months from the start of
            operation). Display-only metadata for the payback page's
            plan-vs-forecast comparison; 0 (or omitted) hides it.
        gen_fuel_price_uah_per_l:
          type: number
          format: double
          minimum: 0
          description: >
            Generator fuel price, UAH per litre without VAT. Generator
            hours count in the economics only once the price and the
            chosen method's consumption are set.
        gen_fuel_method:
          type: string
          enum: ["per_kwh", "per_hour"]
          description: >
            Fuel accounting: per kWh of the generator meter or per hour
            of running.
        gen_fuel_consumption_l_per_kwh:
          type: number
          format: double
          minimum: 0
        gen_fuel_consumption_l_per_h:
          type: number
          format: double
          minimum: 0
      required:
        - distribution_uah_per_kwh
        - transmission_uah_per_kwh
        - supplier_margin_uah_per_kwh
        - other_fees_uah_per_kwh
        - export_discount
        - degradation_uah_per_kwh
        - include_vat
        - vat_rate
        - ess_capacity_kwh
    SMTPSettings:
      type: object
      description: Mail server, without the password.
      properties:
        host:
          type: string
          example: smtp.gmail.com
        port:
          type: integer
          example: 587
        tls:
          type: string
          enum: [starttls, implicit, none]
        username:
          type: string
        from:
          type: string
          example: СЕС Моніторинг <alerts@example.com>
        timeout:
          type: string
          example: 20s
      required: [host, port, tls, username, from, timeout]
    AlertSettingsBase:
      type: object
      properties:
        enabled:
          type: boolean
        check_interval:
          type: string
          description: How often freshness is sampled (10s..1h).
          example: 1m
        stale_after:
          type: string
          description: Silence that counts as a lost connection (1m..24h, >= check_interval).
          example: 10m
        repeat_interval:
          type: string
          description: Reminder cadence for an ongoing outage; "0s" disables reminders.
          example: 6h
        notify_recovery:
          type: boolean
        smtp:
          $ref: "#/components/schemas/SMTPSettings"
        recipients:
          type: array
          description: Default address list, inherited by organizations without their own.
          items:
            type: string
      required:
        - enabled
        - check_interval
        - stale_after
        - repeat_interval
        - notify_recovery
        - smtp
        - recipients
    AlertSettings:
      allOf:
        - $ref: "#/components/schemas/AlertSettingsBase"
        - type: object
          properties:
            smtp_password_configured:
              type: boolean
              description: Whether a password is stored. The password itself is never returned.
            saved:
              type: boolean
              description: False when the payload is the config.yaml fallback.
          required: [smtp_password_configured, saved]
    AlertSettingsUpdate:
      allOf:
        - $ref: "#/components/schemas/AlertSettingsBase"
        - type: object
          properties:
            smtp_password:
              type: string
              nullable: true
              description: >
                Omitted or null keeps the stored password, "" clears it,
                any other value replaces it.
    OrgAlertSettings:
      type: object
      properties:
        enabled:
          type: boolean
        recipients:
          type: array
          description: Replaces the default list for this organization; empty inherits it.
          items:
            type: string
      required: [enabled, recipients]
`
