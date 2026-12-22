# Robot Cell Performance Dashboard

Compares cycle times and faults of industrial robots that run the same program. Controllers or a gateway send every cycle and every fault over a small JSON API. The application shows which robot is slower, which one stops more often, and whether a repair helped.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run through its
pages, forms and API with test data, plus unit tests for medians, interrupted cycles, late faults and the comparison.
No real robot or controller was connected. It has not been used in production: compare the figures with a stopwatch
on one robot before you rely on them.

## Features

- **Live page**: every robot with its state, the open fault and its last 50 cycles.
- **Fair comparison** on one program: median, spread and lost time against the best robot. Waiting for doors, parts or other robots is taken out.
- **Faults per 1000 cycles**, running time between faults, mean length and technical availability for each robot.
- **Codes and robots in one table**: shows whether a fault belongs to one robot or to all of them.
- **Slow drift**: save a good period as the reference and get a note when the robot becomes slower.
- **Notes** for repeated faults and for robots left at reduced speed.
- **Fault log** with who looks after it, what was found, and what helped the last time.
- **Fixes** with the fault rate before and after the work.
- **Import** of cycles and faults as CSV, and CSV export of all figures.

## Set up

1. Add **cells** and **robots**. The code of a robot must be the one that it sends.
2. Create an API token with the role Cell operator, and let each controller or gateway send its cycles and faults.
3. Programs and fault codes appear by themselves with the first message. Give programs a target, and codes a category and an instruction.
4. After some good days, open a robot and save the period as its **reference**.

Use the same program code on all robots that do the same work. Different paths need different codes, otherwise the comparison means nothing.

## Rules and formulas

- Own time = cycle time − waiting time. All medians use the own time.
- A cycle with a fault inside counts as a cycle, but its time is left out of medians and spread.
- Medians come from classes that are 0.2% wide, so they are exact to about 0.2%.
- Slower than best = (median − best median) ÷ best median. Only robots with enough undisturbed cycles are compared (30 by default).
- Lost time = undisturbed cycles × (median − best median).
- Faults per 1000 cycles = faults ÷ cycles × 1000.
- Running time = length of all cycles without the time in faults. Waiting is included.
- Time between faults = running time ÷ faults. Mean length = time in faults ÷ faults.
- Technical availability = running time ÷ (running time + time in faults). Time without work is in neither value, so this is not OEE.
- Alarms that arrive while the robot is already stopped belong to the first fault. They do not count as new ones.
- A fault ends with the “cleared” message, by hand, or at the start of the next cycle. When that cycle had already started before the fault, it ends with the cycle.
- A fault counts with its whole length in the period in which it started.
- Fix: faults per 1000 cycles in up to 30 days before and after the work, both periods equally long.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8032 and enter the setup code printed in the terminal.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8032` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

Run the unit tests with `go test ./...`

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Live | `/dashboard` | Viewer |
| Compare robots | `/compare` | Viewer |
| Fault analysis | `/analysis` | Viewer |
| Fault log | `/faults` | Viewer |
| Fixes | `/fixes` | Viewer |
| Robots | `/robots` | Viewer |
| Programs | `/programs` | Viewer |
| Fault codes | `/codes` | Viewer |
| Cells | `/cells` | Viewer |
| Import | `/import` | Robot engineer |
| Settings | `/settings` | Robot engineer |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
|---|---|
| Viewer | see all pages and exports |
| Cell operator | also look after faults, clear them and write notes; the role for tokens that send data |
| Robot engineer | also robots, programs, codes, cells, references, fixes, import, settings, faults that do not count |
| Administrator | also users, API tokens, audit trail, backup |

## API

Create a token under API tokens.

    TOKEN=...
    BASE=http://127.0.0.1:8032/api/v1

    # one finished cycle. wait, override (speed in %), result and at are optional
    curl -X POST $BASE/cycles -H "Authorization: Bearer $TOKEN" \
      -d '{"robot":"R-101","program":"WELD-12","seconds":41.8,"wait":3.2,"override":100,"result":"ok","at":"2026-12-22T06:00:42Z"}'
    {"added":true,"robot":"R-101"}

    # a fault starts, and is cleared later
    curl -X POST $BASE/faults -H "Authorization: Bearer $TOKEN" \
      -d '{"robot":"R-101","code":"GRIP-07","text":"Part lost","at":"2026-12-22T06:14:10Z"}'
    curl -X POST $BASE/faults/clear -H "Authorization: Bearer $TOKEN" -d '{"robot":"R-101"}'

    # state of all robots, comparison on one program
    curl $BASE/robots -H "Authorization: Bearer $TOKEN"
    curl "$BASE/compare?program=WELD-12&from=2026-12-15&to=2026-12-21" -H "Authorization: Bearer $TOKEN"

`at` of a cycle is its end. Send the cycles of a robot in order. A repeated cycle or fault is recognised by its time and not counted twice, so a gateway may send again after a lost connection. Always send `at` in that case.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/cycles` | Cell operator |
| POST | `/api/v1/faults` | Cell operator |
| POST | `/api/v1/faults/clear` | Cell operator |
| GET | `/api/v1/robots` | Viewer |
| GET | `/api/v1/compare` | Viewer |
<!-- /endpoints -->

## Limits

- No driver for a robot controller, OPC UA or a fieldbus. The robot program, the PLC or a gateway has to call the API.
- Waiting time is only known when the robot program measures it. Without it, a robot that waits looks slow.
- A fault that arrives after its cycle does not mark this cycle as interrupted. Send faults before the cycle, and import them first.
- Cycles older than the last stored one of a robot are refused by the API and left out by the import.
- Cycles are summed by hour. Single cycles are kept only for the last 50 of each robot.
- Hours, days and the retention time follow the clock of the server. There are no shift models and no planned time, so there is no OEE.
- This is a display, not a safety function. It must not be used to decide whether a robot can move or a cell can be entered.
- No email or SMS messages.
- All data is held in memory. How many robots one computer can serve was not measured.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
