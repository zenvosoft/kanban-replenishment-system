# Kanban Replenishment System

Triggers line-side refills when bins run low. Every container at the line carries a card. When the
container is empty, the card goes back as a signal, a material handler picks the refill on the next
round, and everybody can see which line runs out next.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by an automated run
through its pages, forms and API with test data. The calculations also have unit tests (`go test ./...`).
It has not been used in production, and no bar code reader, button or sensor was connected: try it with
your own data and devices first.

## Features

- **Kanban loops** link one part to one point of use: store address, container, pieces per container,
  demand, replenishment time and safety. The number of cards is calculated from them.
- **Cards** have their own number (K12-03) and are printed with a Code 39 bar code. A card shows old text
  after a change of the loop, and is then listed for printing again.
- **Signals** come from a scan, a button on the rack page or the API. A double scan is refused. An empty
  bin can be entered later with the time it was really empty.
- **Pull list** by route: lines that are already empty first, then the earliest due time. Bins the store
  cannot fill are marked as short, with a reason and an expected date.
- **Trips** list the picked bins in the order of the stops. Partly filled bins are booked with the pieces
  that are in them, and bins can be put back.
- **Run-out estimate** for every running refill, so that a line that will not last is visible before it stops.
- **Lost cards** are replaced by a new number that takes over the bin and its running refill. The old number
  is refused. A card check lists cards that have not moved for three normal rounds.
- **Card count review** compares each loop with the real use and the real delivery times of the last weeks
  and says where to add or remove a card.
- **Reports** show on-time delivery, average and slowest refill and the time lines stood without a full
  bin, by route, point of use, part or store address, with CSV export.
- **Working time** decides what is late: hours outside the shifts do not count.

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

Needs Go 1.24 or later. There are no other dependencies.

    go run .

Open http://127.0.0.1:8010. On the first start, the console prints a setup code for creating the
administrator.

| Variable | Default | Purpose |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8010` | Address to listen on. Use `0.0.0.0:8010` to reach it from other computers |
| `DATA_DIR` | `data` | Folder for the database. Back it up, or use "Download backup" |
| `TLS_CERT`, `TLS_KEY` | empty | Certificate files for HTTPS |
| `COOKIE_SECURE` | empty | Set to `true` behind an HTTPS proxy |

Use HTTPS when the application is reached over a network.

## Set up

1. Set the working days and hours under "Working time".
2. Add routes, points of use and parts, then the loops. Or paste a list under "Kanban loops", "Import".
3. Issue the cards of each loop. Choose "stand full at the line" for bins that are already there, or
   "have to be filled" to start the loop with signals.
4. Print the cards, put one on each bin, and confirm the print.

The import takes 15 columns in this order, separated by commas, semicolons or tabs. If one line has an
error, nothing is imported:

    part,description,unit,point,point_name,line,route,source,container,qty,daily_demand,lead_hours,safety_pct,trigger,cards
    BRG-6204,Ball bearing 6204,pcs,A10,Gearbox station,Line A,Tugger A,S-01-03,Blue bin,50,480,4,25,empty,4

## How the numbers are worked out

- Cards = demand per working hour × replenishment hours × (1 + safety ÷ 100) ÷ pieces per container,
  rounded up. If the card goes back when the bin is empty, one more is added, because that bin no longer
  covers anything. Example: 480 a day in 16 hours is 30 an hour; 30 × 4 h × 1.25 ÷ 50 = 3, plus 1 = 4 cards.
- Due time = signal + replenishment time, counted in working hours.
- Runs out = last signal + pieces at the line ÷ demand per working hour. It uses the planned demand and is an
  estimate.
- On time = delivered by the due time ÷ delivered × 100.
- A line is empty from the signal of its last full bin until the next delivery. This is only known for
  loops whose card goes back when the bin is empty.
- The card count review uses the same formula with the pieces used per working day and the replenishment
  time that nine of ten refills did not exceed. It needs five signals, five deliveries and five working days.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Scan a card | `/scan` | Team member |
| Pull list | `/pull` | Viewer |
| Trips | `/trips` | Viewer |
| Points of use | `/points` | Viewer |
| Kanban loops | `/loops` | Viewer |
| Signals | `/signals` | Viewer |
| Performance | `/reports/performance` | Viewer |
| Card count review | `/reports/sizing` | Viewer |
| Card check | `/reports/cards` | Viewer |
| Parts | `/parts` | Viewer |
| Routes | `/routes` | Viewer |
| Working time | `/settings` | Material planner |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
| --- | --- |
| Viewer | Read everything |
| Team member | Also send signals, pick, deliver, mark the store as short, cancel signals, replace lost cards |
| Material planner | Also manage parts, routes, points, loops, cards and the working time, and import |
| Administrator | Also manage users, API tokens, the audit trail and backups |

## API

An administrator creates tokens under "API tokens". Use a team member token for buttons and scanners.

    curl -X POST http://127.0.0.1:8010/api/v1/signals -H "Authorization: Bearer TOKEN" \
      -d '{"card":"K12-03","ref":"button-7-000123"}'

    curl -X POST http://127.0.0.1:8010/api/v1/scans -H "Authorization: Bearer TOKEN" \
      -d '{"card":"K12-03","step":"pick"}'

    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8010/api/v1/pull-list?route=1"
    curl -H "Authorization: Bearer TOKEN" "http://127.0.0.1:8010/api/v1/loops?state=trouble"
    curl -H "Authorization: Bearer TOKEN" http://127.0.0.1:8010/api/v1/signals/1

A new signal answers 201. If the card is already signalled, or the same `ref` is sent again, the existing
signal is returned with status 200 and nothing is booked twice. `at` is optional and takes the time the
bin was empty, such as `2026-06-01T08:30:00Z`. The step of a scan is `empty`, `pick` or `deliver`. A
refused request answers 422 with an `error` text.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| GET | `/api/v1/loops` | Viewer |
| GET | `/api/v1/pull-list` | Viewer |
| POST | `/api/v1/signals` | Team member |
| GET | `/api/v1/signals/{id}` | Viewer |
| POST | `/api/v1/scans` | Team member |
<!-- /endpoints -->

## Limits

- The stock in the store is not kept. Kanban signals say what to move, not what is on the shelf. The store
  can only be marked as short by hand.
- Cards that go to an outside supplier are not sent anywhere. No emails or orders are created.
- Buttons, sensors and scanners connect through the API or type like a keyboard. No device was tested.
- Breaks, holidays and different shifts per line are not in the working time.
- The demand of a loop is entered or imported. It is not read from a production plan.
- One server process per data folder. The database is held in memory, so it suits one plant rather
  than a whole group.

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
