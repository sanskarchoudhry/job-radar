# job-radar

Automated job discovery, resume-based LLM scoring, spreadsheet tracking, and push notifications written in Go. Runs locally or serverless on GitHub Actions with automatic deduplication.

## How It Works

```text
LinkedIn Guest + ATS Boards (Greenhouse, Lever, Ashby, Workday)
                          │
                          ▼
               Deduplicate (seen.json)
                          │
                          ▼
   Gemini Extraction & Fit Scoring (gemini-3.5-flash-lite)
          + candidate resume.txt context
     (HTTP 503 retry backoff; capped offline fallback)
                          │
                          ▼
         Deterministic Go Policy (policy.go)
      (enforces YOE, scope, and core-stack caps)
                          │
          ┌───────────────┴───────────────┐
          ▼                               ▼
  jobs_tracker.xlsx               Google Sheets API
  + desktop notify-send           + ntfy phone push
```

## Key Features

- **Multi-source fetching:** Polls LinkedIn public guest endpoints alongside Greenhouse, Lever, Ashby, and Workday boards configured in `companies.json`.
- **Resume-first scoring (no title bans):** Feeds a plain-text, gitignored `resume.txt` alongside each job description into Gemini (`generateContent` with structured JSON `responseSchema`) so roles aren't blindly rejected just for titles like `"Senior"`, `"SDE II"`, or `"L5"`.
- **Deterministic post-LLM guardrails:** Extracts structured fields (`min_yoe`, `max_yoe`, `primary_languages`, `is_backend_or_distributed`, `is_people_manager`) and enforces strict Go-level score caps after the LLM responds—backed by regex YOE extraction that ignores company-history boilerplate and `"preferred"` phrasing.
- **Resilient API handling:** Uses `gemini-3.5-flash-lite` with typed `httpStatusError` retries (`2s`, `4s` backoff, up to 3 attempts) strictly on `HTTP 503`. If the API is unavailable, it falls back to a deterministic keyword scorer capped at `5/10` (below logging and alert thresholds) so outages don't trigger false high-fit notifications.
- **Deduplication & state tracking:** Tracks seen postings in `seen.json` and logs qualifying roles (`6+/10`) to `jobs_tracker.xlsx` and Google Sheets, with phone push alerts via `ntfy` (and `notify-send` on Linux desktops).
- **Hands-off cloud scheduling:** Runs on GitHub Actions using temporary runtime secrets wiped via `if: always()`, committing only `seen.json` back with `[skip ci]`.

## Deterministic Scoring Policy (`internal/scorer/policy.go`)

| Condition (from JD + extracted fields) | Max Score |
| --- | --- |
| People-management / executive scope in JD | `2` |
| `min_yoe >= 5` or `max_yoe >= 9` | `2` |
| `min_yoe == 4` or `max_yoe >= 8` | `5` |
| `max_yoe == 7` | `6` |
| Non-core primary stack (backend/distributed, `min_yoe <= 3`) | `6` |
| Non-core primary stack (other) | `4` |
| Offline keyword fallback (API unavailable) | `5` |

> Primary stack checks fall back to title keywords only when the job description omits `primary_languages`, preventing sloppy titles from overriding explicit JDs.

## Project Layout

```text
cmd/radar/             Entrypoint, CLI flags (-since), resume loading
internal/config/       Environment and configuration loading
internal/domain/       Core types (RawJob, Evaluation, JobScorer)
internal/fetcher/      LinkedIn & ATS fetchers + filtering
internal/limiter/      Rate limiting
internal/notifier/     ntfy & desktop notifications
internal/pipeline/     Scan orchestration
internal/pubsub/       Event coordination
internal/scorer/       Gemini client, retry logic, offline fallback, policy.go
internal/sink/         Excel (jobs_tracker.xlsx) & Google Sheets sync
internal/store/        seen.json persistence
.github/workflows/     GitHub Actions cron workflow (radar.yml)
```

## Local Setup

### Prerequisites

- Go (version matching `go.mod`)
- A Gemini API key from Google AI Studio
- *(Optional)* A Google Cloud service account JSON with access to your target spreadsheet
- *(Optional)* An [ntfy](https://ntfy.sh) topic for phone alerts

### Configuration

1. Create a `.env` file (gitignored):

```env
GEMINI_API_KEY=your-gemini-api-key
NTFY_TOPIC=your-unique-ntfy-topic
GOOGLE_SHEETS_ID=your-spreadsheet-id
GOOGLE_APPLICATION_CREDENTIALS=google-credentials.json
# Optional override (defaults to resume.txt)
RESUME_PATH=resume.txt
```

2. Place a plain-text copy of your resume in `resume.txt` (gitignored, contact details optional). If omitted, the scorer falls back to a built-in profile summary.
3. Place your service account key at `google-credentials.json` (gitignored) if syncing to Google Sheets.

### Test, Build & Run

```bash
# Run unit tests with the race detector
# (Mock HTTP 429 warning logs in internal/scorer tests are intentional.)
go test -race ./...

# Build binary
make build

# Run a 2-hour lookback scan
./job-radar -since 2h
```

> Close `jobs_tracker.xlsx` in Excel/LibreOffice Calc before running local scans so updates aren't overwritten or locked.

## Cloud Deployment (GitHub Actions)

The workflow at `.github/workflows/radar.yml` runs on a 30-minute offset cron (`7,37 * * * *` UTC) and supports manual triggers (`workflow_dispatch`). It uses `actions/checkout@v7` and `actions/setup-go@v7`, serializes runs with `concurrency`, injects secrets for the scan, removes temporary credential files in `if: always()`, and pushes `seen.json` back with `[skip ci]`.

### Required Repository Secrets

Add these under **Settings → Secrets and variables → Actions**:

| Secret | Description |
| --- | --- |
| `GEMINI_API_KEY` | Gemini API key from Google AI Studio |
| `NTFY_TOPIC` | Your private `ntfy` topic name |
| `GOOGLE_SHEETS_ID` | Target spreadsheet ID from the sheet URL |
| `GOOGLE_CREDENTIALS_JSON` | Full JSON contents of your service account key |
| `RESUME_TXT` | Plain-text resume loaded into `resume.txt` at runtime |

If you edit code locally while Actions is active, run `git pull --rebase` first so your branch includes the latest `seen.json` commits.

## Google Sheets Tip: Highlight Today's 9+ Matches

Add a **Conditional formatting** rule over `A2:J` (**Format cells if → Custom formula is**), with the sheet time zone set to your local zone (e.g., `(GMT+05:30) India Standard Time`):

```text
=AND(IF(ISNUMBER($A2), INT($A2)=TODAY(), LEFT($A2, 10)=TEXT(TODAY(), "yyyy-mm-dd")), ISNUMBER($D2), $D2>=9)
```

## Notes & Known Limitations

- **GitHub Actions cron timing:** Scheduled workflows are best-effort and public repos can experience throttling or multi-hour delays even on a 30-minute cron. For guaranteed intervals, trigger `workflow_dispatch` externally or run the binary on a small VPS.
- **LinkedIn guest endpoints:** Public endpoints can throttle datacenter IPs (`HTTP 429`/`999`) more aggressively than residential connections and occasionally return truncated snippets.
- **ATS board slugs:** Company endpoints change over time (for example, returning `HTTP 404` or `422`), so `companies.json` benefits from periodic pruning.
- **Gemini quota scope:** Free-tier RPM/TPM/RPD limits apply per Google Cloud project, not per API key.
- **Private repo usage:** Standard GitHub Actions minutes are free on public repositories; switching to private draws from monthly free-tier runner minutes.
