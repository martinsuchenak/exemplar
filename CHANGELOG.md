# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
A release takes its notes from its section here (`task release` refuses a
version without one); see [docs/development.md](docs/development.md#releasing).

## [Unreleased]

### Added

- A built-in detector, so exemplar no longer needs Presidio.
  `anonymiser.detector` (`--detector`, `ANON_DETECTOR`) is `native` or
  `presidio`. Left empty, it is `presidio` when `anonymiser.presidio_url` is
  set and `native` otherwise, so existing setups keep working. A server
  with only an anonymisation key now ingests, and `anonymise --local`
  needs no flags. A detector setting that does not fit (`presidio` without
  a URL, `native` with one, an unknown name) stops the server at start.
- The native detector reads people's names from the text itself: after a
  title or a greeting, on the line after a sign-off, in quoted reply and
  forward headers, and from embedded lists of given names and surnames,
  with every word of a name it found then found again elsewhere. Common
  words and places that are also names (`Will`, `Grace`, `Victoria`) need a
  cue, and street and organisation words (`Thomas Street`, `Victoria
  Police`) stop a name. It needs a few MiB of memory where Presidio needs
  gigabytes.
- `anonymiser.detector = "combined"` runs the native detector and Presidio
  together and replaces what either finds: the native cues and checks plus
  the model's names in prose. Nomad takes `-var detector=combined`, Compose
  `EXEMPLAR_DETECTOR=combined`. `anonymiser.presidio_url` can point at any
  service that answers Presidio's `/analyze`, such as Presidio with a
  bigger model.
- `exemplar compare-detectors <files>… --presidio-url URL` measures one
  detector against another on your own files, on your machine (native
  against Presidio by default; `--reference`, `--candidate`): values each
  found, per entity type, and the candidate's recall. `--show` lists the
  values only one found (original data, to stderr).
- Payment card numbers (Luhn check), IBANs (mod-97 check) and IPv4 and
  IPv6 addresses are found by exemplar's own patterns, whatever the
  detector. Only Presidio found them before.

### Fixed

- A surname on its own (`Ms Lane`, `gus.hill@…`) took a fake first name,
  even beside the full name (`Sarah Lane` became `Kenneth Huang` but `Ms
  Lane` became `Ms Caitlin`). Full names are now faked first, so a lone word
  keeps the role its full name gave it, and a new lone word the native
  lists know only as a surname gets a last name.
- Problems a Strix security scan of the native detector found:
  - Card and IPv6 scanning took time growing with the square of the text
    on long runs of digit groups or colons (`1234 1234 …`, `::x::x…`): 200
    KB took about a minute, so a few uploads could hold every run slot.
    Both now take time in step with the text.
  - A card number, IBAN or IP address beside a hyphen (`…1111-ref`,
    `10.0.0.1-10.0.0.50`) was found but left unchanged, while the report
    counted it as replaced. It is now replaced.
  - A name written surname first in a quoted header (`From: Vancliff,
    Ottoline <…>`) was left as it was. It is now faked, sharing its fakes
    with `Ottoline Vancliff`, and addresses of a `To:` line split at commas
    are each read.
  - `Dear Sarah J. Vancliff,` left the surname: the initial's dot was taken
    for the end of the greeting. The whole name is now faked, and an
    initial stays one letter.
  - `docker-compose.yml` overwrote `ANON_DETECTOR` and `PRESIDIO_URL` set
    in `.env` or the shell with empty values, so `ANON_DETECTOR=native`
    beside a Presidio URL quietly ran Presidio. `EXEMPLAR_DETECTOR` still
    wins; without it `ANON_DETECTOR` is kept. The URL is read from
    `EXEMPLAR_PRESIDIO_URL` only, so a generic `PRESIDIO_URL` another tool
    exports cannot send text to its host.
- Problems a second Strix scan found:
  - Headers quoted in a body with CRLF line endings, as mail bodies have,
    kept a name with no address after it (`From: Ottoline Vancliff`).
    `Bcc:`, `Reply-To:`, `Sender:` and `Resent-From:` lines are now read
    too.
  - A surname-first header with no address took any two capitalised words
    around a comma (`From: Sydney, Australia`). Without an address, one word
    must now be a known given name or surname and none a common word.
  - IPv6 addresses with few digits (`fd00::1`, `cafe::babe`) were found but
    came out unchanged. Their hex letters are now faked too, all but the
    first two.
  - The Presidio client read an answer of any size, and built an offset
    table of the whole text for each 200,000-character chunk, so a large
    file in `compare-detectors` took memory growing with the square of its
    size. Answers over 16 MiB now fail, and offsets are built per chunk.
- Problems a third Strix scan found:
  - A card number after another number (`Order 88213 4111 1111 1111
    1111`) was missed: only the start of a run of digit groups was tried.
    Every group is now tried as a start.
  - An IPv6 address with `::` at either end (`::2024`, `fe80::`) lost its
    colons when found, so every `2024` in the file was replaced instead.
    The colons are now kept.
  - Brackets after a header name counted as an address, so `From: Sydney,
    Australia (AU)` was taken as a person and `Sydney` replaced
    throughout. Brackets now count only when they hold an `@`.
  - Names in other alphabets (`Иван Петров`, Greek names, `Łukasz`) were
    found but left unchanged, or split at a letter outside Latin-1. They
    are now faked.
  - A name after a bare address (`To: noreply@…, Rufus Tallow <…>`) or
    on a folded header line was kept. Both are now read.
  - `anonymise --local` sent the text to Presidio without a word when
    `PRESIDIO_URL` or `anonymiser.presidio_url` was set. It now says so
    on stderr, naming the host; `--presidio-url ""` keeps the text on the
    machine.
- Problems a fourth Strix scan found:
  - The replacement count and the report counted every value found, even
    one no replacement changed, so a run could print `1 replacements`
    and list a fake while the output was the input. They now count only
    what was changed. A value found but changed nowhere is counted as
    unreplaced: `anonymise` warns on stderr (even with `--quiet`),
    `ingest` shows it in its status column, and the API returns
    `unreplaced` and `X-Exemplar-Unreplaced`. The counts in reports drop
    for that reason too: a part of a longer name (`Priya` in `Priya
    Okonkwo`) is no longer counted as its own replacement.
  - A label in front of a card number or IP address (`Account Number
    4111 1111 1111 1111-expiry`, `Mobile 192.168.1.20-ref`) made the
    value a bank account or phone number, which beside a hyphen was left
    as it was. Card numbers, IBANs and IP addresses now win over labelled
    patterns, and any value found only beside a hyphen or inside an
    identifier is replaced there.
  - A window over a reference number and the head of a card could pass
    the card check and leave the card's other groups (`6107 5017 8567
    4111 1111 1111 1111`). Overlapping card windows, and number values
    that overlap, are now taken as one.
  - Cards written a group per table cell (`4111,1111,1111,1111`) were not
    found. Three to five cells of digits next to each other that make a
    card are now replaced.
  - The fix for `From: Sydney, Australia (AU)` dropped `From: Ottoline
    Vancliff (Sales)`. A name of two or more words with brackets after it
    is taken again. `To: Ottoline Vancliff, Rufus Tallow` is now split
    at the comma; before, neither name was replaced.
  - `compare-detectors` sent the text to a Presidio URL from
    `PRESIDIO_URL` or the config file without saying so, while its help
    called it local. It now names the host on stderr, and its help says
    the text goes to Presidio. A charset a file names is no longer
    printed in its skip reason without `--show`.
  - `exemplar.nomad`'s validation messages now start with a capital, as
    older Nomad versions require.
- Problems a fifth Strix scan found:
  - The unreplaced count missed values still in the output: one replaced
    in one place and left in another (`Call 0412 345 678 … INC-0412 345
    678`), a name from a header or column also inside a file name or
    reference (`Lane-2024.pdf`, `vancliff-8891`), or one inside a longer
    value replaced elsewhere. The output is now read back and every value
    found is looked for in it; one standing with no letter or digit
    beside it, outside a fake, is counted. This also ends a slow-down
    that grew with the square of a large CSV's rows.
  - Phone, account, tax, Medicare and BSB numbers and amounts beside a
    hyphen (`INC-0412 345 678`, `ABN 51 824 753 556-x`) were left as
    they were. Numbers of every kind are now replaced there.
  - Cards written a group per cell caught ordinary figures (a year beside
    four amounts) and then changed those figures everywhere in the file,
    prose included. They are now taken only in a table that names a card
    (`Card number`, `Visa`…), and their cells are changed only there.
  - Cards written a group per cell were not found in XLSX at all. They
    now are, as text or as numbers.
  - A place ending in a word such as `Region` (`Katherine Region`) was
    taken for a person, and a name that is also a word (`Brook` after
    `Anna Brook`) was replaced as the word too (`the brook`). Place words
    now make a phrase no name, and such a name is replaced only as
    written or in capitals.
  - `anonymise --detector native` without `--local` ran on the server's
    detector, which may send the text to Presidio, without a word. It is
    now refused, as `--patterns-only` already was.
- Problems a sixth Strix scan found:
  - The unreplaced count and `--check` skipped email parts whose name
    gives no format: a calendar part named `.ics`, or an attachment
    rewritten by its media type (`notes.dat`, `text/csv`). They are now
    read back as they were rewritten.
  - A Presidio error's reason phrase was copied into the error, so a
    wrapper that put the text there had it printed by
    `compare-detectors` without `--show` and written to a server's log.
    The standard text for the status code is used instead, and the body
    shown locally is quoted.
  - A card written a group per XLSX cell was reported as replaced but
    kept when a cell held several runs (part of it bold). The new group
    now goes in the cell's first run.
  - A column heading that only starts with "card" (`Cardboard`) made the
    table's figures cards. Only the words for a card count now.
  - A wide table row of card-shaped groups took time growing with the
    square of its width (15 s for 32,000 cells). It is now linear.
  - An XLSX shared string used in many cells was copied once per cell
    while looking for cards, so a 14 KB workbook could take over a
    gigabyte. Only the first 256 bytes of a cell are read for that now.
- Problems a seventh Strix scan found:
  - The unreplaced count missed values in a multipart email's preamble
    and epilogue, in an HTML page's scripts, styles and attributes, and
    in a rewritten attachment whose extension is over five characters
    (`staff.markdown`, renamed without one). All of these are now read
    back; a renamed attachment keeps the extension of a format the
    anonymiser reads.
  - A failure reading Presidio's answer (a malformed reply, JSON that
    does not decode) put the answer's bytes, which can quote the text,
    in a server's log and in `compare-detectors` output. Such failures
    are now named by kind.
  - `compare-detectors` printed any entity type Presidio answered with.
    Only the types asked for are taken now.
  - Cards written a group per cell were found only in the first data row
    when a title row stood above the labels. A label in any earlier row of
    the table now counts, and each sheet is its own table.
  - A card group in a number cell under a `Phone` column made the XLSX
    fail with overlapping edits. The cell is now rewritten once.
  - An XLSX shared string used in many cells was read whole for each to
    look for column labels, so a 3 KB workbook could take tens of
    seconds. Only short cells are read as labels now.
- Problems an eighth Strix scan found:
  - The unreplaced count read only detection's text of an HTML template
    (`page.html.twig`, `.j2`), so a value left in its markup was not
    counted. Its literal text is now read whole, as a page's is.
  - The built-in detector took only the given name when a name's words
    were split by a non-breaking space, two spaces or a tab, leaving the
    surname. A single space character of any kind now joins them, and two
    spaces or a tab do after a given name before a word that is no
    ordinary word.
  - Mobile numbers written `(04) 1234 5678`, `04 1234 5678` or
    `0412.345.678` were not found without a phone label. They are now.
  - A Presidio URL that could not be read was quoted, password and all,
    in the error `compare-detectors` and a server's log show. It is no
    longer quoted.
  - `--check` could not list the values the unreplaced warning sends you
    to it for (`Lane-2024.pdf`, `vancliff_budget_2024.xlsx`). It now
    lists file names and identifiers kept from the original, as
    `identifier`.
- Problems a ninth Strix scan found:
  - Surnames with an apostrophe (`O’Sullivan`, `O’Brien`) were not found
    when typed with the typographic apostrophe word processors and mail
    clients use, or written `&#8217;` in HTML. They now are.
  - A number glued to a word of another script (`电话0412 345 678`,
    `卡号4111 1111 1111 1111`, `Телефон…`) was found but not replaced, and
    not counted as left over. A word of another script now ends a word
    for the replacement and the count, as it does for the patterns.
  - A name split by an inline HTML tag (`Priya <b>Okonkwo</b>`) was found
    but neither replaced nor counted. It is now counted as unreplaced, in
    pages and in emails' HTML bodies.
  - A base64 delivery report (`message/delivery-status`) was written back
    as plain text under its base64 label, so it could not be decoded and
    what was left in it was not counted. It keeps its encoding now.
  - The Presidio client followed redirects, sending the text again to
    whatever host a 307 or 308 named. It follows none now.
  - An answer from Presidio with far more entities than its text could
    hold was kept for every chunk, so a hostile service could fill memory.
    Such an answer now fails the file.
  - Anonymising a large text took about 30 times its size in memory with
    the built-in detector. The name finder now reads at most 1 MiB at a
    time and sizes its word list once, and the unreplaced count indexes
    only the values' words: a 48 MB text peaks at about 580 MB instead of
    1.5 GB. `exemplar.nomad` sets `GOMEMLIMIT` to 90% of the task's memory.
- Problems a tenth Strix scan found:
  - A payment card written one group per cell of a CSV or XLSX table was
    left as it was, and not counted, when another file in the batch had
    already given the joined card text a fake that is not a card (a header
    display name written as the card). The cells now get a card fake of
    their own.
  - The unreplaced count took time in proportion to cells times values, so
    a 600 KB contact list took about 7 minutes. It now grows with the
    output's length.
  - The pass that reads words in capitals again mapped each name it found
    back by walking every line it read, so a text of many lines in
    capitals took minutes. It now looks each one up directly.
  - A JSON key is never changed, but it was not read for the count either,
    so a name or number found in a value and also used as a key stayed
    uncounted. Keys are now counted.
  - An attached message in quoted-printable was written back as plain text
    under its quoted-printable label, so it decoded broken and what was
    left in it was not counted. It keeps its encoding now.
  - Presidio's answer was decoded whole before its entities were counted,
    so a 15 MiB answer of tiny entities held over 600 MiB. It is now read
    one entity at a time and refused as soon as it holds too many.
  - When the PDF library refused a file, its message, which can quote any
    name in the PDF (terminal escapes too), was printed in the skipped or
    failed reason and the server log. Only the step that failed is named
    now.

### Changed

- `docker-compose.yml` runs Presidio only with the `presidio` profile
  (`COMPOSE_PROFILES=presidio` and `EXEMPLAR_PRESIDIO_URL` in `.env`), and
  `exemplar.nomad` only with `-var detector=presidio`. Without them,
  exemplar runs on its own and needs no Presidio memory.
- `--patterns-only` is now the old name for `--detector native`.

### Upgrading

- **Docker Compose and Nomad switch to the native detector** unless told
  otherwise. To keep Presidio, add `COMPOSE_PROFILES=presidio` and
  `EXEMPLAR_PRESIDIO_URL=http://presidio:3000` to `.env`, or run the job
  with `-var detector=presidio`. The server logs its detector at every start
  (`anonymiser detector=native ingest=true`), so check the log after
  upgrading. Compose and Nomad always pass the detector variables, empty
  or not, and they win over the config file, so a Presidio URL set only in
  a mounted `exemplar-config.toml` is ignored there: move it to `.env` or
  the job's `-var detector=…`. Other setups that set
  `anonymiser.presidio_url` (or `PRESIDIO_URL`) themselves keep Presidio.
- A server with an anonymisation key and no Presidio URL used to refuse
  ingest; it now ingests with the native detector.

## [0.6.0] - 2026-11-10

### Changed

- `push-mailpit` is now `push-smtp`: it speaks plain SMTP, so it sends to
  smtp4dev or any other test server as well as Mailpit. Its config moves to
  `[smtp] addr` and its env vars to `EXEMPLAR_SMTP`, `EXEMPLAR_SMTP_USER` and
  `EXEMPLAR_SMTP_PASSWORD`. The old command name, `[mailpit] smtp` and the
  `MAILPIT_SMTP*` env vars still work. A new name beats an old one of the
  same kind, and as usual any env var beats the config file.
  The summary line names the `X-Exemplar-Run` header as well as the Mailpit
  tag, since smtp4dev has no tags.

## [0.5.2] - 2026-10-31

### Fixed

- Tax file numbers and Medicare card numbers are anonymised. exemplar asked
  Presidio for them, but its default setup finds neither, so they came
  through unchanged. They are now found after their labels (`TFN:`,
  `Medicare No.`, a column of them), and without one when a number stands
  alone, written as they are, and its check digit holds.
- Presidio is asked only for the types its default setup can find, so it no
  longer logs "doesn't have the corresponding recognizer" for ABNs, ACNs,
  tax file numbers, Medicare numbers and organisations on every request.

## [0.5.1] - 2026-10-31

### Fixed

- An ingest batch can come in several runs (more files than one request
  takes): each run numbers its fixtures on after the highest the batch
  already holds in the dataset. A second run under the same `--batch` used
  to start again at 001 and fail every file whose name the first had taken.

## [0.5.0] - 2026-10-31

### Added

- `exemplar anonymise --check` lists on stderr what each output holds
  exactly as its input did (email and web addresses, numbers of six digits
  or more, names, capitalised words), and `--check-json FILE` (or `-`)
  writes the same as JSON for a pipeline. The comparison runs where the
  command runs, with a server too. See
  docs/anonymisation.md#anonymise-without-ingesting.
- A number after a phone label (`Tel:`, `Mobile`, `Fax`, `Ph`, `Direct:`)
  is a phone number in any country's format, and a run of names written in
  capitals (`PETRA VANCLIFF`) is read again title-cased, so Presidio finds
  it; only the lines holding such runs are sent again.
- Record schemas can describe another system's records: keys in any case
  (`companyName`), `bool`, `const`, values picked from tables and read key
  by key (`status.id`), `optional` (null with a chance) and `hidden`
  fields, ints and amounts as text, `record.number`, and `object` and
  `list` fields that nest a whole tree (an account, its contacts, deals and
  their projects) in one record. See
  docs/generation.md#records-for-another-system.
- `exemplar generate --schema-file` sends schema files with the request,
  for it alone, and `--lists` gives lists such as a target system's own
  user and status IDs (`schema_files` and `lists` in the API); a schema
  names the lists every request must give in `request_lists`.
- `exemplar generate --local` makes records with no server, about people
  made up from the seed, and prints them as JSON.
- A schema file can say the oldest exemplar it works with
  (`exemplar = "0.5"`); an older release refuses it with that reason.
- Admins can add, change and remove record schemas on a running server,
  with no restart: `exemplar schemas add`, `update` (with `--if-version`
  to lose no one's change) and `remove`, and `POST`, `PUT` and `DELETE`
  on `/api/v1/record-schemas`. The server checks each file, catalogues
  included, before storing it in the database, and audits every change.
  `exemplar schemas show` (`GET /api/v1/record-schemas/{name}`) prints a
  schema's file (a server file's to admin keys only), and `schemas list`
  says where each came from. See
  docs/generation.md#schemas-added-through-the-api.
- The exemplar-seed skill walks an agent through filling a system with
  sample data: write the schema, fetch the target's lists, generate,
  transform and seed. `docs/examples/crm-account.toml` is a worked example.

### Changed

- A generate request that names no record schemas makes only those whose
  `request_lists` it gives (or any of whose lists it gives, so a missing
  one is named), instead of failing on one that needs lists.
- `docker-compose.yml` and `exemplar.nomad` give Presidio one worker per
  run and hold 4 runs at once (up from 2 and 1). Presidio's single default
  worker let only one file be checked at a time, however many runs the
  server held; with 4, about four times as many files are anonymised a
  minute. Presidio needs about 768 MiB more memory per worker: the Nomad
  job's `runs` variable sets the runs, the workers and both tasks' memory
  together, and Compose takes `PRESIDIO_WORKERS`. See
  docs/deployment.md.

### Fixed

- Bound PDF parsing as its formats' budgets do: a page whose text objects
  cover too many grid cells, or a form or page whose content streams decode
  past a total, is refused instead of multiplying into many times the
  file's size in memory, and a page's rewriting stops at its deadline
  rather than walking every match against every object. Small PDFs could
  otherwise hold gigabytes of work.
- Cap how deeply a formula's structured references may nest (8; Excel
  writes none deeper than three) and stop rewriting a workbook whose caller
  is gone. A workbook of nothing but nested brackets made the server burn a
  core for hours inside one request and then die on a stack overflow.
- Bound record generation before the work is done: a `lines` count is
  capped at 100 like a list's, catalogue entries a `lines` field draws are
  charged to the record's own value cap, records generation holds one of
  `storage.max_concurrent_runs` run slots of its own, and a cancelled
  caller stops the build at the next record. A small request could otherwise make
  the server build gigabytes of records, and two together kill it.
- Detecting a column of people reads a sheet's columns again at most 8
  times: a sheet of tens of thousands of columns, each teaching the next a
  name, was otherwise read once per column.

## [0.4.0] - 2026-10-30

### Added

- Anonymise and ingest read PDFs, rewritten in place by PDFium (Chrome's
  PDF engine) run inside exemplar as WebAssembly: no CGO and no other
  service, and each file gets its own engine with a memory cap and a
  deadline. Each text object holding a match is drawn again with the fakes
  at the same place, size and colour, in the standard font nearest its own;
  annotations and form fields are flattened into the page first, links are
  kept with their addresses rewritten, and every image is replaced with a
  grey one. Metadata, bookmarks and other strings outside the pages are
  rewritten; scripts, embedded files, XMP metadata, the structure tree and
  page thumbnails are dropped and listed. Password-protected and scanned
  PDFs are refused. A PDF attached to an email is rewritten in place when
  the profile says `attachments = "anonymise"`. See
  docs/anonymisation.md#pdf. The binary grows by about 12 MB; its
  third-party licences are in THIRD_PARTY_NOTICES.md, shipped in the
  archives and images.
- Bank account numbers and BSBs are found by their labels (`BSB: 062-000`,
  `Account No. 1234 5678`) and by column or key labels (`BSB`, `Account
  Number`), in every format, and replaced digit by digit.

### Changed

- The server logs why a detector call failed: the status Presidio
  returned, the network error or the timeout, never a file, its name or
  what Presidio said back. Callers still learn only that the detector is
  unavailable.
- `exemplar.nomad`, `docker-compose.yml`, `.env.example` and
  `task test:presidio` use Presidio 2.2.362, the version exemplar is tested
  against, instead of `latest`. docs/deployment.md says Presidio needs a CPU
  that exposes AVX (on a virtual machine, CPU type `host`).

## [0.3.0] - 2026-10-30

### Added

- Anonymise and ingest read XLSX workbooks: cell text and the strings
  cells share, formulas' strings, comments old and threaded, tables, pivot
  caches, charts, text boxes, links to other workbooks, connections and the
  file's properties. A sheet named for a person is renamed within Excel's
  rules, and every formula, chart and pivot cache that refers to it
  follows. A column labelled `Name`, `Email`, `Phone`… marks the cells
  below it, as in a CSV, including phone numbers typed as numbers. Macros,
  printer settings and other parts nothing reads are dropped and listed.
  An XLSX attached to an email is rewritten in place when the profile says
  `attachments = "anonymise"`. See docs/anonymisation.md#xlsx.

### Changed

- A column of people is found without a label that says so. Once
  detection has run, a CSV column, sheet column or JSON key whose values
  are mostly known people (by distinct values, or by cells when one name
  fills most rows) has its other name-like values taken for people too.
  Before, a column such as `Account Manager` lost only the names the
  detector happened to find. See docs/anonymisation.md#documents.

- A value under a labelled CSV column or JSON key that is a placeholder
  (`N/A`, `TBD`, `Total`, `unknown`…), or a value under a phone label with
  fewer than 6 digits, is no longer taken for what the label names. Before,
  its fake replaced it everywhere in the file, so every "Total" could
  become a person's name. Detection still reads these values.
- A CSV column or JSON key whose label ends in a phone or email label
  (`Mobile Phone`, `homePhone`, `Work Email`) marks its values as one, as
  `Phone` and `Email` do. Before, numbers in such a column were left as
  written unless the detector knew their country's format.

### Security

- A name written as a mention (`@Sarah Lane`, as Outlook, Teams and Office
  comments write them) is replaced, in emails and every document format;
  before, a known name right after an `@` was left as written. The `@` of
  an address still only ever precedes a faked domain.
- A phone number written with its calling code (`+234 801 234 5678`) is
  replaced in any country's format. Before, only Australian numbers and
  the formats Presidio knows were found, so most other countries' numbers
  were left as written in free text.
- A phone number right after a name is replaced. Presidio can run a name
  into the number beside it ("Sarah Lane 0412"), and that name's match
  kept the number from being found; a detected name now loses its words
  with no letter first. This affects every format.

## [0.2.0] - 2026-10-30

### Added

- MCP: `list_datasets` takes a `query`, words matched in dataset names,
  descriptions and tags, and `search_fixtures` a `query` matched in fixture
  names.
- CLI: every command that takes a dataset takes its name as well as its id
  (`exemplar generate crm-contacts …`), except `datasets delete`;
  `datasets list` and `fixtures list` take `--query`. Over REST,
  `GET /api/v1/datasets/{id}` takes a name and both lists take `?query=`.
- `exemplar review <dataset>` walks a quarantine dataset's unreviewed
  fixtures one at a time: each opens in its default app, you approve,
  reject or skip it, and its local copy is deleted.
- `exemplar fixtures download-all <dataset> --dir DIR` writes every fixture
  that matches the list filters to a directory.
- The config file is also read from `~/.config/exemplar/` (or
  `$XDG_CONFIG_HOME/exemplar/`, `%AppData%\exemplar\` on Windows) when the
  current directory has none, so the CLI can keep `client.server` there.
- Server: `storage.max_concurrent_runs` (default 2) caps how many ingest and
  anonymise runs are held at once, together; a run past the cap gets `429`
  before its upload is read, where before any number of concurrent runs (one
  per key, and a write key can mint more keys) buffered their uploads in
  memory together.

### Changed

- MCP: `search_fixtures` takes `dataset`, a dataset's id or name, instead of
  `dataset_id`, and returns the dataset it searched.

### Security

- Anonymise: RTF and DOCX files that split into millions of tokens (a file
  of nothing but escapes, or of nothing but tiny tags) are refused on a
  token budget, and a DOCX may no longer expand past 256 MiB however well it
  compresses, where before one such file multiplied into many times its size
  in memory while it parsed.
- Revoking a key or disabling an account now also stops transfers already in
  flight (large fixture downloads, exports, imports, ingests and anonymise
  runs): the authentication middleware re-checks the key about every 10
  seconds while a transfer streams, where before a revoked key could finish a
  transfer it had started.
- A long upload or download that moves no bytes for two minutes is ended,
  where before a client that stopped sending or reading held the request,
  and an ingest or anonymise run slot with its memory, for up to an hour.
- Ingest checks for an admin key and a configured anonymiser before it takes
  a run slot, so other keys cannot hold the shared slots.
- `backup` creates its database snapshot with mode 600 from the start,
  where before it was briefly readable by others while it was written.
- DOCX errors name a part only by the name Office gives it, never a part
  name, element name or relationship id the sender chose.
- Key names follow the account name rules (1-64 letters, digits, `.`, `_`
  or `-`); keys already issued keep their names.
- `golang.org/x/net` 0.62.0 (GO-2026-6860, GO-2026-6866; exemplar did not
  use the affected package).

## [0.1.0] - 2026-10-28

### Added

- Licensed under the Apache License 2.0 (`LICENSE`, `NOTICE`).
- A library of test fixtures in datasets (global, workspace and quarantine),
  with accounts, scoped API keys, dataset visibility rules and an audit log.
- Synthetic data: a registry of fake people and companies, and generated
  emails, documents and records (built-in and custom TOML schemas) about
  them, reproducible from a seed.
- Ingest of real emails and documents (text, Markdown, CSV, TSV, JSON,
  HTML, Twig and Jinja templates, DOCX, RTF) through Presidio into a
  quarantine dataset, where every fixture is reviewed before use.
- The anonymise tool: files in, anonymised files out in the same format,
  storing nothing, for any key over REST or the CLI, or locally with
  `--local`; and a skill (`skills/exemplar-anonymise`) that lets agents use
  it without reading the originals.
- A REST API, a read-only MCP server and a CLI over the same services.
- Export and import of datasets between instances, host backups and
  restores, and pushing fixtures to Mailpit.
- Deployment: a Docker image, Docker Compose and Nomad setups with Presidio.
- Releases: binaries for Linux, macOS and Windows (amd64 and arm64) with
  checksums, SBOMs, keyless cosign signatures and build provenance, macOS
  binaries signed with a Developer ID and notarized by Apple, a
  signed multi-arch image at `ghcr.io/martinsuchenak/exemplar`, and a
  Homebrew cask (`brew install --cask martinsuchenak/tap/exemplar`).

[Unreleased]: https://github.com/martinsuchenak/exemplar/compare/v0.6.0...HEAD
[0.6.0]: https://github.com/martinsuchenak/exemplar/compare/v0.5.2...v0.6.0
[0.5.2]: https://github.com/martinsuchenak/exemplar/compare/v0.5.1...v0.5.2
[0.5.1]: https://github.com/martinsuchenak/exemplar/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/martinsuchenak/exemplar/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/martinsuchenak/exemplar/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/martinsuchenak/exemplar/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/martinsuchenak/exemplar/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/martinsuchenak/exemplar/releases/tag/v0.1.0
