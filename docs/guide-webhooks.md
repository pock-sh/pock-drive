# Webhooks

A webhook tells your service when something changes in a folder: a file
arrives, gets a new version, is moved, renamed, shared or trashed. The drive
POSTs each event to your URL, signed with a secret only you and the drive
know.

> **Permission:** the `webhooks` capability, and the `manager` role on the
> folder for a person. A [service account](guide-services.md) may watch any
> folder it can read.

## Subscribe

`POST /api/v1/nodes/{id}/webhooks`

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/nodes/$FOLDER/webhooks" \
  -d '{"url": "https://hooks.example.com/drive", "event_types": ["file.created", "file.updated"]}'
```

```json
{"id": "01a201b9-05c3-7674-89c4-a083f5dc35d7", "node_id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1",
 "url": "https://hooks.example.com/drive", "event_types": ["file.created", "file.updated"],
 "include_descendants": true, "created_by": {"id": "…", "name": "Ada"},
 "created_at": "2026-11-22T05:27:12Z", "secret": "whsec_XgM0…"}
```

Store `secret` now: this is the only answer that contains it.

| Field | Default | |
| --- | --- | --- |
| `url` | required | `https`, at a public internet address (private and local addresses are refused). Redirects aren't followed. |
| `event_types` | `["*"]` | Event types to send ([the list](api.md#core-shapes)); `*` is every significant one. Routine events (listings, previews, searches) are never sent. |
| `include_descendants` | `true` | Also events on everything below the folder. |

The item must be a folder (422 otherwise). You only ever receive events on
items the webhook's owner can read.

Where the operator has turned databases on, each commit to a database in the
folder sends `database.committed`, and replacing a database's file outside a
transaction (an upload, a restore) sends `database.replaced`
([Databases](guide-databases.md#follow-its-commits)).

## What arrives

```http
POST /drive HTTP/1.1
Host: hooks.example.com
Content-Type: application/json
User-Agent: pock-drive-webhooks/1
X-Drive-Event: file.created
X-Drive-Delivery: 01a201bc-af1a-75ff-97c1-b4036a456408
X-Drive-Signature: sha256=949a5ce28185b4071ed3d1a3e555ad8822f49f10b42c2047d86c1dcbb38fcce5

{"actor": {"kind": "user", "id": "01a201b3-6907-7480-8b26-61849bd51064", "name": "Ada"},
 "at": "2026-11-22T05:31:12.523374Z",
 "data": {"mime": "text/plain", "name": "hk.txt", "parent_id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1",
          "size": 10, "version": 1, "version_id": "01a201bc-aecd-7b90-a4b7-7d2ee8d0d029"},
 "id": "01a201bc-af0d-7d36-b578-6836b7ebaa7e",
 "node": {"id": "01a201bc-aece-7a6f-87a7-1ee763484f45", "kind": "file", "name": "hk.txt",
          "parent_id": "01a201b8-fc8a-7a9a-b4f9-3aaf7e174af1", "path": "/Docs examples/hk.txt",
          "uri": "https://drive.example.com/n/01a201bc-aece-7a6f-87a7-1ee763484f45"},
 "type": "file.created"}
```

- `actor.kind` is `user` (a person), `service` (a service account), `link`
  (someone using a share link), `system` or `admin_override`.
- `data` depends on the event type: a rename sends `{"from": "hk.txt", "to": "hk2.txt"}`.
- `node.path` is the path at the time of the event.
- `node` is left out when the item no longer exists.

Answer with any 2xx within 10 seconds. Do slow work after answering.

## Verify the signature

`X-Drive-Signature` is `sha256=` followed by the lower-case hex HMAC-SHA256 of
the **raw request body**, keyed with the whole secret, `whsec_` included.
Compute it over the bytes you received, before parsing the JSON, and compare
in constant time. Reject anything that doesn't match.

```sh
# A captured body in body.json and the header value in $SIG:
expected="sha256=$(openssl dgst -sha256 -hmac "$WEBHOOK_SECRET" -hex < body.json | sed 's/^.* //')"
[ "$expected" = "$SIG" ] && echo valid || echo INVALID
```

```js
// Node 20+: a receiver with no dependencies, saved as hook.mjs
import { createHmac, timingSafeEqual } from 'node:crypto'
import { createServer } from 'node:http'

const secret = process.env.WEBHOOK_SECRET // whsec_…

export function verify(rawBody, header) {
  const expected = Buffer.from('sha256=' + createHmac('sha256', secret).update(rawBody).digest('hex'))
  const got = Buffer.from(header ?? '')
  return got.length === expected.length && timingSafeEqual(got, expected)
}

const seen = new Set() // use a database in production
createServer((req, res) => {
  const chunks = []
  req.on('data', (c) => chunks.push(c))
  req.on('end', () => {
    const raw = Buffer.concat(chunks)
    if (!verify(raw, req.headers['x-drive-signature'])) return res.writeHead(401).end()
    res.writeHead(204).end() // answer first, work after
    const id = req.headers['x-drive-delivery']
    if (seen.has(id)) return // a retry of one already handled
    seen.add(id)
    const event = JSON.parse(raw)
    console.log(event.type, event.node?.path)
  })
}).listen(process.env.PORT ?? 8080)
```

```python
# Python 3, standard library only: a receiver saved as hook.py
import hashlib, hmac, json, os
from http.server import BaseHTTPRequestHandler, HTTPServer

SECRET = os.environ["WEBHOOK_SECRET"].encode()  # whsec_…

def verify(raw_body: bytes, header: str) -> bool:
    expected = "sha256=" + hmac.new(SECRET, raw_body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, header or "")

seen = set()  # use a database in production

class Hook(BaseHTTPRequestHandler):
    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if not verify(raw, self.headers.get("X-Drive-Signature")):
            self.send_response(401); self.end_headers(); return
        self.send_response(204); self.end_headers()  # answer first, work after
        delivery = self.headers.get("X-Drive-Delivery")
        if delivery in seen:
            return  # a retry of one already handled
        seen.add(delivery)
        event = json.loads(raw)
        print(event["type"], event.get("node", {}).get("path"))

HTTPServer(("", int(os.environ.get("PORT", 8080))), Hook).serve_forever()
```

The signature carries no timestamp, so the drive can't stop an old delivery
being replayed by whoever captured one. Use `X-Drive-Delivery`, which is the
same on every retry of one delivery, to handle each delivery once.

## Retries

A delivery that doesn't get a 2xx within 10 s is tried again after 10 s, then
20 s, 40 s and so on up to 30 minutes apart, for 24 hours. Then it is marked
`failed`. Every try sends the same body, describing the item as it was when
the delivery was made (moments after the event), so a later rename or move shows up as its own event. If
you can no longer read the item, the delivery stops and is `failed`.
Every matching event gets a delivery, including one whose change committed
after a later event's. While a long transaction is open on the drive's
database server, new deliveries wait until it ends.
Deliveries for one webhook aren't ordered: sort by the event's `at` if order
matters.

See what happened to recent deliveries:

`GET /api/v1/webhooks/{id}/deliveries`

```json
{"items": [{"id": "…", "event_id": "…", "event_type": "file.created", "status": "delivered",
            "attempts": 1, "response_code": 204, "last_error": "",
            "created_at": "2026-11-22T05:40:01Z", "delivered_at": "2026-11-22T05:40:01Z"}]}
```

## Manage

| To | Call |
| --- | --- |
| List a folder's webhooks | `GET /api/v1/nodes/{id}/webhooks` |
| Stop one | `DELETE /api/v1/webhooks/{id}` |
| Read its recent deliveries | `GET /api/v1/webhooks/{id}/deliveries` (newest 100) |

> **Note:** listing, deleting and reading deliveries need the `manager` role
> on the folder, which a service account never has. For now an admin does
> those for a service.

Need events without a public URL? An app that stays open can read
`GET /api/v1/stream` instead ([Live updates](api.md#live-updates)).
