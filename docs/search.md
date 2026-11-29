# Search: how it ranks, the knobs, and the eval

Search (`GET /api/v1/search`, the web search page, MCP `search`) and ask-a-folder
(`GET /nodes/{id}/passages`, MCP `find_passages`) share one pipeline in
`api/internal/core/search.go`, `passages.go` and `relevance.go`. API shapes are
in [api.md](api.md#search).

## Pipeline

1. **Candidates**, each query permission-filtered in SQL:
   - **Filenames** (`nodes.name`, trigram index): names holding every one of
     the query's *telling words* (stop words and question words dropped; a word
     counts by its English stem when that is a prefix of it, so "reports" finds
     `Fire_Report.pdf`); then, only if that leaves less than a page, names
     holding at least half of them (first 2,000, most words first). The live
     box (`quick=1`) still wants every word, as typed. Typos: when no name
     holds every telling word, names that nearly hold each word of 5 letters
     or more (pg_trgm word similarity ≥ 0.6) join after them, if those words
     are at least `MinCoverage` of the telling words ("melborne" → `Melbourne
     office`, "kitchn" → `Kitchen_set.usd`). They count as a partial name match.
     Shorter words are left out: "park" is as near `Fork_payload` as a typo.
   - **Text, literal** (`chunks.tsv`, `simple` config): passages holding every
     word as written. Codes and numbers stay exact (`RFI-042`, `C/7`, `3.2`).
     These are *literal* matches and are never held back by the floor.
   - **Text, English** (`chunks.tsv_en`, `english` config, migration 0015):
     passages covering at least `MinCoverage` (half) of the telling words in
     any form, ranked by how many they cover, then `ts_rank_cd`. "does the
     building meet fire safety requirements" → `build | meet | fire | safeti |
     requir`, needing 3.
   - **Meaning**: the query's EmbeddingGemma 2 vector against chunk vectors
     (HNSW), nearest 200.
2. **Fusion**: reciprocal rank (k = 60) over the three lists; literal evidence
   breaks ties.
3. **Rerank** (when `DRIVE_RERANK_URL` is set): the best `RerankPool` (30)
   candidates go to a cross-encoder (llama.cpp `--reranking`, `/v1/rerank`)
   as *name + best keyword passage + best semantic passage* (≤ 1,000 chars).
   Its score orders them and becomes `relevance`. Candidates past the pool
   stay only if literal.
4. **Floor**: weak hits are held back (counted in `hidden`, shown with
   `all=1`):
   - with the reranker: relevance < `RerankFloor` (0.07) on its word alone; a
     hit that also has similarity ≥ `SimFloor` or a keyword match needs only
     `RerankSupported` (0.02): two signals agreeing. Also anything under
     `RerankRatio` (5%) of the best hit. The reranker reads text only: a hit
     whose best passage is a picture, a video shot or a sound (its text is
     just the file name) is kept on similarity as without the reranker
     (≥ `SimFloor` and within `SimDrop` of the best), and its relevance is
     the better of the two. Without this, "giraffe" or "aerial photo" found
     nothing once reranked.
   - without it: a meaning-only hit needs similarity ≥ `SimFloor` (0.66) and
     within `SimDrop` (0.08) of the query's best; keyword and name hits already
     met their coverage floor.
   Literal matches of every word always stay. Only *plausible* held-back hits
   (a keyword or name match, or similarity ≥ `SimLow`) count in `hidden` and
   come back with `all=1`; the rest of the vector neighbourhood is dropped, so
   an out-of-domain query reports `hidden: 0` rather than "200 weaker matches".

5. **Name tiers** (after fusion and again after a rerank): hits whose name
   matches as a whole rank above everything else, by class, folders first
   within a class; fusion (or the reranker) orders the rest and within a
   class. See "Names above contents".

If the embedder is down, search is keyword + filename only (`semantic:
false`). If the reranker is down, slow (`DRIVE_RERANK_TIMEOUT_MS`, default
1500) or errors, results keep the fusion order and floor (`reranked: false`);
a search never fails because of it.

## Names above contents

Typing a folder's name has to find the folder. Fusion alone did not: a name
is one list, so a folder found by its name scores at most 1/61, while any
file that mentions the same words and is near them in meaning is in two
lists (2/61). Searching a project name gave every manifest and README that
mentions it before the project's folder.

Each hit gets a **name class**, comparing normalised names (Unicode NFC,
so a decomposed macOS name matches; lower case; accents folded by the shared
`foldFrom`/`foldTo` table, which migration 0044's `drive_fold()` uses too; a file's last extension dropped; every run of
punctuation and spaces one space):

| Class | `name_match` | Means | Relevance at least |
|---|---|---|---|
| 5 | `exact` | the name is the query | 1.0 |
| 4 | `prefix` | the name starts with the query (`890 fif` → `890 Fifth Avenue`) | 0.95 |
| 3 | `words` | every telling word (or its stem) starts a word of the name, any order (`fifth 890`) | 0.9 |
| 2 | `contains` | every telling word somewhere in the name (`tower` in `Watchtower`) | 0.8 |
| 1 | `partial`, `typo`, `tag` | some of the words, a near spelling, or tags holding the words | (as before) |

Classes 3-5 are **tiers**: they sort above everything, by class, then
folders before files, then fusion (or rerank) order. Classes 1-2 only
label the hit and lift its relevance; fusion places them. A rerank can
reorder within a tier, never across. `score` is then made monotonic (1 for
the first hit, never rising), so a caller reading scores sees the same
order. `SearchTuning.NoNameTiers` (or `DRIVE_SEARCH_NAME_TIERS=0` on the API)
turns the tiers off, giving the fusion order this replaced, should a name
tier ever bury a better answer; the classes and labels stay.

The candidate queries that find names compare folded names (`drive_fold`,
trigram index `nodes_name_fold_trgm`, built by 0045 with `CREATE INDEX
CONCURRENTLY` so writes to nodes never wait for it; the queries are correct
without it, only slower, while it builds) and order the name pass by
the same classes in SQL, so the 2,000-candidate cut never drops an exact
name in favour of a long one holding the same words.

The live box (`quick=1`) orders by class, then folders, then shorter names.
`lite=1` (the box looking inside files once typing pauses) is the ranked
search at 3 results without the reranker or an audit event; it waits 400 ms
at most for the query's embedding (a full search still waits 3 s).

**The box's first-result budget** (web `lib/searchRows.ts`): names are asked
120 ms after typing pauses and show within ~300 ms (the name search is under
150 ms at 120k files); your own pinned and recently opened items that match
by name show at once; contents are asked at 250 ms with 3+ characters and
follow within ~800 ms. Each keystroke cancels what is in flight. Tested by
`SearchBox.test.tsx` (the timings) and `TestSearchLiteEmbedBudget` (a slow
embedder costs lite at most 400 ms).
`group=folders` returns matching folders separately, ordered by class, then
the caller's pins, then their own frecency (`recent_visits`), depth, name
length and recency. Pins and frecency only order that group, and only the
caller's own.

Query embeddings are kept per person, in a per-process LRU (each person's
10 latest queries, keyed by model and the folded query, for the 200 people
who searched last), so the box's lite search and the results page after it
embed once. It is never shared between people: a shared cache would let
response time tell whether someone else had searched the same words lately.
The embed client refuses a vector holding NaN, an infinity or
only zeros (the query then runs on words alone, `semantic: false`).

macOS bookkeeping files (`._*`, `.DS_Store`, and the rest of `MacNoise`)
never come back from search; they are still stored and listed.

**Click log.** When someone opens a result, the web app sends `POST
/search/opened`, which records a routine `search.result_opened` event (query,
item in the data, rank, section, surface) in their own audit trail. Nothing
reads it yet: it is there so the next ranking change can be judged on what
people open (mean rank of the opened result, how often the pre-selected row
is the one opened).

### Name-vs-content eval

`TestSearchNamesEval` (`api/internal/e2e/search_names_eval_test.go`) is a
fixed, fictional set where the names people type compete with files that
mention them in text and by meaning (a stub embedder places each topic on
its own axis): project folders `Avengers Tower`, `890 Fifth Avenue`,
`baxter-building-refurb`, `Café Mjölnir`, an archived `Avengers Tower
(2024)`, a scanned `floor-atlas.pdf` with no text, and two content
questions whose answers are inside files. It needs no embedder and runs with
the e2e suite:

```sh
cd api && go test -count=1 -v -run TestSearchNamesEval ./internal/e2e/
```

| Ranking | Answer first | MRR@10 |
|---|---|---|
| Before (feat/roadmap-1 e6e1d1d) | 4 / 12 | 0.507 |
| Name tiers off (`NoNameTiers`, folded names) | 4 / 12 | 0.535 |
| Name tiers on | **12 / 12** | **1.000** |

Before, `avengers tower` gave `project.manifest.json` first and the folder
fourth; `890 fifth` and `cafe mjolnir` gave a reference note first, and
`cafe mjolnir` didn't find `Café Mjölnir` at all. The two content questions
were first both before and after. The test fails if the tiers miss a case or
if, without them, more than half already pass (the set must keep showing the
problem).

Not yet measured: `TestSearchEval` (real EmbeddingGemma vectors, needs the
embedder tunnel) and `TestScale`. Both should be re-run before release;
the main eval's queries are mostly questions, which rarely match a name as a
whole, so its MRR should not move.

### Embeddings: what is used, what is not

Used: EmbeddingGemma 2 (Q8_0 GGUF on llama.cpp, 768-d, L2-normalised, cosine
HNSW). Queries are embedded as `task: search result | query: …` and passages
as `title: <file name> | text: <chunk>`, as the model card asks; pictures,
video shots and sound windows have their own vectors. Each chunk records its
`model_version`.

Not used, follow-ups (none needs a model change; the ones marked † need
re-embedding or a worker change, so a backfill):

- Folders have no vector: "the Avengers project" finds the folder only by
  name. A folder vector (its name and path, or the mean of its files') †.
- Passage titles are the file name only; the folder path would help files
  named `notes.md` †.
- Chunks ignore headings; heading-aware chunks with the heading in the
  title †.
- The question prompt (`task: question answering`) for `find_passages`
  queries; the passages side is unchanged, so this needs only an eval run.
- Pictures carry no caption vector the text search or the reranker can read
  († captioning); search by image (a picture as the query) is not offered.
- The reranker is off in production (see "Reranker deployment").
- A parity check of the Q8_0 server against the reference model on a few
  fixed strings, to catch a broken quantisation or server upgrade; the NaN
  and zero-vector guard above only catches the worst case.

## Tags, browse paging and sorting

Search takes tag filters (`tag`, repeatable; also `tag:<filter>` tokens in
`q`), described in [api.md](api.md#tags): positive filters of one group are
OR-ed, groups and negations AND-ed, at most 20, over the node's effective tags
(its own plus its folders'). They are applied inside every candidate query, so
all the passes above see only matching nodes. A query equal to a tag's value
or last name segment counts as an exact name match. A query of several words
counts as a (non-exact) name match on a node whose effective tags hold every
word, as words of a value or a name's last segment ("vitra chair" with
`model.maker:vitra` and `model.category.furniture.chair`). Tags holding only
some words add nothing, so "model invoice" in a folder tagged `model` does not
lift every file below it past the relevance floor.

With tag filters or other filters and **no `q`**, search browses instead of
ranking: newest first, `match: "filter"`, no relevance.

| Param / field | |
|---|---|
| `tag` | Filter, e.g. `model.category.furniture`, `model.constructor:vitra`, `model.width:50..120`, `-model.status:draft`. A value starting with `=` matches the rest exactly (`spec:=>5` finds the value `>5`). |
| `sort=tag:<name>`, `order=asc\|desc` | Browse only. Orders by a property's value: numbers numerically, then text, nodes without it last (in both directions). With `q`, or any other `sort`, 422. |
| `cursor` | Browse only: an offset cursor, the `next_cursor` of the previous page. With `q`, 422. |
| `limit` | A browse allows up to 200 (default 30); ranked search stays at 100. Over MCP, `search` takes at most 50 (default 20; a larger value falls back to 20). |
| `next_cursor` | In the result; null on the last page. Ranked results carry none. |
| `capped` | In the result, when a browse looked at only the newest 20,000 matches (`maxCandidates`) and pages end there. Absent otherwise. |

A `folder_id` outside a folder-limited token's root is 404 from `/search` (and from `/tags`, `/tags/values`, `/tags/facets`).

Facets (`GET /tags/facets`) count over the same set: the 5,000 newest
readable matches when browsing, or the hits (at most 100, `capped` when 100
came back) when `q` is set. With `q` the query is embedded once per request
and each active filter group costs one more ranked search, for at most 6
groups; further groups are counted over the fully filtered hits.

### Changes for existing callers

- `tag:<filter>` tokens in `q` are now parsed as filters and taken out of the
  words. A malformed one is 422 `invalid`, also when an existing saved search
  holding it runs (edit its `q` to fix it). The live box (`quick=1`) leaves a
  malformed token in the words instead.
- A folder-limited token gets 404 `not_found` for a `folder_id` outside its
  root, as if the folder did not exist.
- New fields, all additive: `next_cursor` and `capped` on the result, `tags`
  on every node.

## Relevance (absolute, 0-1)

`relevance` on each hit means the same thing for every query, unlike `score`
(relative to the best hit). The UI words it: **≥ 0.7 Strong match**, **≥ 0.4
Good match**, below that **Partial match**.

- Reranked: `sigmoid((logit − RerankCenter) / RerankScale)` with center 0,
  scale 2 for Qwen3-Reranker (its probabilities are turned back into logits;
  bge-reranker returns logits directly).
- Not reranked: the best of similarity mapped linearly from `SimLow` 0.60 → 0
  to `SimHigh` 0.80 → 1; a whole-name match 1.0, every telling word in the
  name 0.8, every word in a passage 0.7, a partial keyword match 0.35.
- Either way, at least the name class's relevance (exact 1.0, prefix 0.95,
  words 0.9, contains 0.8), so a hit ranked first for its name never reads
  as a partial match.

Why these numbers (EmbeddingGemma 2 Q8_0, measured with the eval set below):
the best *unrelated* file scores cosine 0.54-0.60 for out-of-domain queries
and 0.63-0.79 for in-domain ones that ask about something else; target files
score 0.68-0.84. Cosine alone can't separate them (the old 0.25 cut-off let
everything through), hence the floor relative to the best hit and the
reranker. Qwen3-Reranker logits: targets −2.8 … 10.2 (p10 2.7), out-of-domain
best −10.9 … −9.4.

## Knobs

Code defaults live in `core.DefaultSearchTuning` (`relevance.go`); the eval
can override any of them with `DRIVE_EVAL_TUNING='{"SimFloor":0.64}'`.

| Env (API) | Default | |
|---|---|---|
| `DRIVE_RERANK_URL` | unset (off) | llama.cpp server with `--reranking` |
| `DRIVE_RERANK_KEY` | `DRIVE_EMBED_KEY` | bearer key |
| `DRIVE_RERANK_MODEL` | `qwen3-reranker-0.6b-q8_0` | sent as `model` |
| `DRIVE_RERANK_SCORES` | `probability` | `logit` for bge-reranker-v2-m3 (then retune `RerankCenter` -3, `RerankScale` 1.5, `RerankFloor` 0.08) |
| `DRIVE_RERANK_TIMEOUT_MS` | 1500 | per rerank call; past it, fusion order |
| `DRIVE_SEARCH_NAME_TIERS` | on | `0` turns the name tiers off (fusion order, as before) |

Re-measure after changing the embedder, the reranker or their quantisation:
the floors are model-specific.

## Reranker deployment

`deploy/dev-reranker/reranker.yaml` (namespace `drive-dev`, reach it with
`scripts/reranker-tunnel.sh`, started by `scripts/dev.sh`) and
`deploy/prod/reranker.yaml` (NetworkPolicy admits drive-api only).

**Production runs without it for now.** On the synthetic eval it changed the
relevance scores but not the order (MRR 0.967 either way). On the production
drive (72 judged queries, 2026-10-29, see "Eval on a live drive") it beats
fusion on MRR (0.906 vs 0.883), nDCG@10 (0.816 vs 0.795) and answerable
queries finding nothing (0 vs 3.3%), but shows more noise (precision@10
0.580 vs 0.655: furniture and shelving queries rank similar-looking pictures
higher, as it can't read them), at ~250 ms more per full search. Worth
turning on once pictures and video shots carry captions it can read, and
re-measured with more real queries. To turn it on: add `reranker.yaml` to
`deploy/prod/kustomization.yaml`, set `DRIVE_RERANK_URL:
http://reranker.pock-drive.svc:8080` and `DRIVE_RERANK_MODEL:
qwen3-reranker-0.6b-q8_0` in `api.yaml`, and apply. Re-measure with real
questions first (an eval built from real search logs). Both run `ghcr.io/ggml-org/llama.cpp:server-cuda12-b11870`
with `ggml-org/Qwen3-Reranker-0.6B-Q8_0-GGUF` on `pock-l40s-1`, sharing the
card like the embedder (no `nvidia.com/gpu` request, ~1.5 GiB VRAM). Remove the
dev one with `kubectl --context pock-edge -n drive-dev delete deploy/reranker svc/reranker`.

Qwen3-Reranker-0.6B was chosen over bge-reranker-v2-m3 (both Q8_0, same
server): equal ranking on the eval, but bge scores spreadsheet rows and
indirect questions near its out-of-domain level (lease schedule target −7.0
vs out-of-domain best −7.4), leaving no safe floor; Qwen keeps a ~6.5-logit
gap. Qwen is ~2.5x slower: ~230 ms vs ~90 ms for 30 passages of 1,000 chars on the L40S (measured through a port-forward, ~40 ms subtracted).

## Eval

`api/internal/e2e/testdata/search_eval.json`: 47 files of a two-project AEC
drive (fire engineering reports, RFIs, minutes, lease schedules, acoustic and
geotechnical reports, invoices, spec sections, site photo captions,
programmes, defects lists, variations…, with near-miss distractors such as a
superseded programme or the other project's lease schedule), 51 questions and
keyword queries with known target files, and 10 out-of-domain queries that
should find nothing. `TestSearchEval` loads it through the real API with real
embeddings and runs every query through `/search`:

```sh
cd api
DRIVE_TEST_EVAL=1 DRIVE_TEST_REQUIRE=1 \
DRIVE_TEST_DATABASE_URL="postgres://drive:drive-local@127.0.0.1:51045/drive?sslmode=disable" \
DRIVE_EVAL_EMBED_URL=http://127.0.0.1:$(gerry port --owner pock-drive/embedder -q) \
DRIVE_EVAL_EMBED_KEY_FILE=../.local/embedder-key \
DRIVE_EVAL_RERANK_URL=http://127.0.0.1:$(gerry port --owner pock-drive/reranker -q) \
go test -count=1 -run TestSearchEval -v ./internal/e2e/
```

(tunnels: `scripts/embedder-tunnel.sh`, `scripts/reranker-tunnel.sh`).
`DRIVE_EVAL_VERBOSE=1` lists every miss; `DRIVE_EVAL_CALIBRATE=1` prints, per
query, the target's similarity and reranker logit against the best other file,
and the distributions the floors come from; `DRIVE_EVAL_NO_THRESHOLDS=1` just
reports. It runs three modes and fails under these thresholds (set a query or
two below what was measured):

| Mode | MRR@10 | recall@5 | out-of-domain → nothing | results per answerable query | latency p50* |
|---|---|---|---|---|---|
| main before this change, embedder down | 0.196 | 0.196 | 100% | 0.3 | 3 ms |
| main before this change | 0.964 | 1.000 | **0%** | 10.0 (always a full page) | 46 ms |
| `keyword` (embedder down) | 0.833 (min 0.75) | 0.843 (min 0.80) | 100% | 2.0 | 6 ms |
| `fusion` (no reranker) | 0.967 (min 0.92) | 1.000 (min 0.97) | 100% | 3.0 | 47 ms |
| `rerank` (Qwen3-Reranker-0.6B) | 0.967 (min 0.92) | 1.000 (min 0.97) | 100% | 3.1 | 300 ms |
| `rerank` (bge-reranker-v2-m3) | 0.958 | 1.000 | 100% | 3.5 | 160 ms |

\* from a laptop through `kubectl port-forward` (~40 ms per hop); in-cluster
the reranker adds ~230-260 ms (Qwen) to the API's own ~50 ms.

The rerank mode fails if fewer than half its queries come back
`reranked: true` (an unreachable reranker would otherwise just measure fusion
again); `DRIVE_EVAL_VERBOSE=1` also prints the API's warnings.

At scale (`DRIVE_TEST_SCALE=1`, 120k files, no reranker) search costs more
than before this change (stemmed OR keywords and partial names do more work)
but stays well inside its budgets: name query 147 ms (was 10), text 93 ms
(70), broad `plan` 182 ms (141), contractor 117 ms (96), budget 500 ms; the
live box is unchanged (6-91 ms, budget 150).

Caveats: the floors were calibrated on this set, so it flatters them; it is
small (one query ≈ 0.02 MRR) and synthetic. Ranking is already near the ceiling
here without the reranker; what the reranker buys on it is a relevance score
with real separation between answers and noise (the floor stops depending on
one embedding's quirks). Add real queries that went wrong to the set as they
turn up, and re-run before changing a knob.

## Eval on a live drive

`drive-api search-eval` (`api/internal/searcheval`) runs the real search, as
an admin, against the drive it is pointed at, for a judgements file, and
prints each query's results (rank, grade, relevance, match type, kept or held
back by the floor, judged files it never found) and per mode MRR@10,
recall@5, nDCG@10 (graded), precision@10 of what was shown, the share of
answerable queries that found nothing, and the share of no-answer queries
that rightly found nothing. Its database pool is read-only
(`default_transaction_read_only`) and its searches leave no
`search.performed` event, so it can run against production.

Judgements (`api/internal/searcheval/testdata/example.json` is a synthetic
example): queries with files graded 3 (the answer), 2 (clearly relevant) or
1 (related), by node id or by name; a query with none should find nothing.
Real judgements hold real file names: keep them out of git.

```sh
# in a pod with DRIVE_DATABASE_URL and the embedder (env as for serve)
drive-api search-eval -modes keyword,fusion < judgments.json
# reranked, where the reranker is out of reach: record, fill elsewhere, replay
drive-api search-eval -modes rerank -top 0 -rerank-record /tmp/tape.json < judgments.json
DRIVE_RERANK_KEY_FILE=.local/embedder-key drive-api search-eval -fill-tape tape.json -rerank-url http://127.0.0.1:$(gerry port --owner pock-drive/reranker -q)
drive-api search-eval -modes fusion,rerank -rerank-tape /tmp/tape.json < judgments.json
```

`-tuning '{"SimFloor":0.64}'` overrides knobs, as `DRIVE_EVAL_TUNING` does
for the synthetic eval. A replayed tape only answers the candidate pools it
recorded: after a change that alters them, record again (misses fall back to
fusion order and are counted).

Production, 2026-10-29: 72 queries (12 from the search log, 48 labelled from
the drive's files, 12 that should find nothing); before → after typo names
and the reranker's picture rule:

| mode | MRR@10 | R@5 | nDCG@10 | P@10 | found nothing | no-answer empty |
|---|---|---|---|---|---|---|
| keyword | 0.650 → 0.683 | 0.534 → 0.559 | 0.570 → 0.595 | 0.696 → 0.700 | 26.7% → 23.3% | 50% |
| fusion (production) | 0.855 → 0.883 | 0.787 → 0.808 | 0.765 → 0.795 | 0.642 → 0.655 | 3.3% | 41.7% |
| rerank (Qwen3-Reranker) | 0.831 → 0.906 | 0.768 → 0.804 | 0.758 → 0.816 | 0.568 → 0.580 | 5.0% → 0% | 41.7% |

What it showed beyond the knobs: single-word queries for video ("Drone")
score the footage at cosine 0.61-0.65, inside the band where unrelated files
sit (the best unrelated file per query: median 0.657), so the floor can't
tell them apart; and a file with hundreds of numeric chunks (a 607-chunk
Google Earth Studio project) fills most of the 200-neighbour vector pool. Tried and
not kept: ordering by relevance, a wider vector scan with a per-file cap
(P@10 −0.017), lower or higher `SimFloor` (trades precision for recall).
