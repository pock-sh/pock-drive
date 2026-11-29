# Notifications

The bell at the top of the drive tells you when something happens that is
for you: a client sent files through one of your upload links, someone shared
something with you, or a colleague added you to a link's notifications.

> Notifications are off unless your drive's operator turns them on.
> `GET /api/v1/config` has `"notifications": true` when they are.

## What you're told about

| Kind | When | Who |
| --- | --- | --- |
| `link.upload` | Files arrive through an upload link | People subscribed to that link |
| `share.received` | Someone gives you access to a file or folder | You, when the grant names you (not a group, not everyone) |
| `link.added` | Someone adds you to an upload link's notifications | You; it names who added you |

You are never told about your own actions, and never told about something
you can't open. If you lose access later, notifications about it disappear
from your list and your count.

### Uploads through a link

Make an upload link and you are subscribed to it, unless you untick
**Notify me when files arrive**. One visitor sending twelve files is one
notification that grows as the files arrive and says when they finish:

> Sam (via 'Avengers Tower – structural drawings') sent 12 files to Avengers Tower

The **label** you give the link ("who is this for?") is how a notification
names it. Visitors can type their name on the upload page; it is shown as
given, marked "name given by the uploader", since nobody checked it.

Click a notification to see the batch: every file the visitor sent that
you can still open, with **Download all**. If you read it and more files
arrive, the same notification comes back to the top ("+3 new since you
looked").

### Add someone to a link's notifications

Whoever can manage the link can add colleagues: open the link in the share
dialog, find **Also notify**, and search by name or email. Only people who
can already see the folder are offered or accepted, and each link notifies
at most 20 people. The person you add is told you added them, and can stop
with one click.

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" \
  "$DRIVE/api/v1/links/$LINK_ID/subscribers/candidates?q=dan"
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/links/$LINK_ID/subscribers" -d '{"user_id": "…"}'
```

## Read, done and the badge

- The badge counts notifications you haven't seen. Opening the bell clears
  it; the notifications stay unread until you open them or mark them read.
- **Mark all read** marks everything in the inbox read.
- **Done** moves a notification out of the inbox. Done notifications are
  kept 90 days.

```sh
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" "$DRIVE/api/v1/notifications?view=unread"
curl -sS -H "Authorization: Bearer $DRIVE_TOKEN" -H "Content-Type: application/json" \
  -X POST "$DRIVE/api/v1/notifications/read" -d '{"all": true}'
```

The list updates live: the drive's event stream (`GET /api/v1/stream`) sends
`event: notification` when yours change.

## Desktop alerts

In the bell, **Desktop alerts** asks your browser for permission and then
shows an alert when a notification arrives while the drive is in a
background tab. It is per browser and off until you turn it on.

## Stop a notification

Every notification from a subscription has **Stop**. Your subscriptions are
listed at `GET /api/v1/notification-subscriptions`; one you can't use now
(you lost access to the folder) shows as paused.

## Agents

Over MCP, `my_notifications` lists your notifications and
`mark_notifications_read` marks them read. See
[MCP for the drive](guide-mcp.md).

Every route and field is in the [HTTP API reference](api.md#notifications).
