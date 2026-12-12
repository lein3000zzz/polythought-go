---
title: Push relay
description: Alerts on phones, the push relay that carries them to Google's push service, running your own, and what a relay can and cannot see.
---

Polythought can send your users' notifications to the Polythought app on their phones, each
kind as they choose under **Settings → Notifications**. A phone takes them one of two ways,
chosen in the app:

- **Firebase Cloud Messaging (FCM)**, Google's push service, which most Android phones have.
  Only the holder of the app's Firebase credential may send through it, so the server sends
  these through a **push relay** that holds it. The official one, at
  `https://push.lein3000.dev`, is the default.
- **UnifiedPush**, through a distributor app on the phone, such as ntfy. The server sends to
  the phone's endpoint straight, as a Web Push request. No relay is involved.

Every alert is encrypted for the phone it goes to, the same way for both: Web Push message
encryption (RFC 8291), with a key the phone made, which never leaves it, and a secret it
shares only with your server. The relay, FCM and the distributor carry only ciphertext.

## How a phone registers

A phone takes alerts once the user turns them on in the app. The app makes the key and the
secret, and sends them to the server with its FCM token or its UnifiedPush endpoint:
`PUT /api/v1/me/devices/{id}/push`, with the phone's own token. Only the phone itself may do
this, never a browser, an API token or another phone. The server keeps one target for each
phone, with the secret sealed. The app registers again whenever FCM renews its token or the
distributor changes its endpoint, and the new target replaces the old one.
`DELETE /api/v1/me/devices/{id}/push` turns alerts off.

The server checks what a phone gives. The key must be an uncompressed P-256 point and the
secret 16 bytes, both in base64url. An FCM token must be 32 to 2048 letters, digits and
`: _ -`. An endpoint must be https, at most 2048 characters, with no user or password in it.

**Settings → Devices** shows how each phone takes alerts: Firebase, UnifiedPush, or off. It
never shows a token or an endpoint. From there, or from the phone itself,
`POST /api/v1/me/devices/{id}/push/test` sends a test alert at once. It answers whether the
relay or the endpoint took the alert, or why not, so a user can tell where delivery stops.
A phone takes three tests at once, then one a minute.

Revoking a phone drops its target, and so does changing the password, which signs every phone
out. A phone signed out because it was not used for so long keeps its target until the server
removes the phone, a week later.

## The settings

Under **Admin → Config → Phone alerts**:

- **Phone alerts** sends notifications to phones, on to start with. Off, nothing goes to any
  phone, and users' Phone switches are greyed out.
- **Push relay** is the relay's address, `https://push.lein3000.dev` unless you change it.
  Only an admin at a browser changes it, never a token or an agent, as it says where the
  server registers and sends. The server reaches it through the outbound proxy, where one
  is set. It may be inside the server's network, such as a relay beside it in Docker
  Compose.
- **Relay registration** is the server's registration with the relay: an installation ID
  and a key, kept as a secret. The server registers by itself as it first sends to an FCM
  phone, and again when **Push relay** changes, or when the relay no longer knows it. Clear
  it to register again.

UnifiedPush endpoints are addresses the phones give, so the server treats them as it treats
webhooks: https only, public addresses only, checked as each connection is made, unless
**Private addresses** under Network allows the server's own network; through the outbound
proxy; never following a redirect. An endpoint that answers 404 or 410
is dropped, and so is an FCM phone the relay reports gone, so a phone that removed the app
is not sent to again.

A send that fails for now, with the relay or the endpoint down or busy, is tried again with
backoff: after 5 seconds, then twice as long each time, six tries at most. It never holds up
a message on Telegram or by mail. An endpoint has 5 seconds to answer, and no user has more
than two sends running at once, so a user whose endpoints are slow holds up nobody else's
alerts.

## What the relay sees

A relay sees:

- the address of each server that sends through it, and its installation ID;
- each FCM phone's registration token, which names the app on that phone to FCM;
- when an alert goes, and its size, padded to a multiple of 256 bytes;
- how long the alert may wait for a phone that is off.

A relay does not see:

- what an alert says, its kind, its account or its link: all of that is inside the
  ciphertext;
- who the users are, or which account a phone is signed in to;
- anything of UnifiedPush phones, which it never hears of.

A relay could drop or delay alerts, or send one it carried again. It cannot read them, and
it cannot make a new one the app would show: that takes the phone's key and secret, which
only your server and the phone have. Each alert carries a random ID and the time it was
made, so the app can drop one it has had already, or one too old. FCM, as Google's service,
sees what the relay sees, and delivers to the phone.

## Running your own

The app on a phone takes FCM pushes only from the Firebase project it was built with. The
official app is built with the official relay's project, so a relay of your own is for an
app you build yourself, with your own Firebase project. Otherwise keep the official relay,
or have phones use UnifiedPush, which needs no relay at all.

To run one:

1. In the Firebase console of your project, make a service account that may send messages,
   such as the Firebase Admin SDK's, and download its JSON key.
2. On a machine with a public address and a domain pointing at it, put the key beside
   `deployments/docker-compose.pushrelay.yml` as `fcm.json`, readable by the container's
   user (uid 65532), and start it:

   ```sh
   PUSHRELAY_DOMAIN=push.example.com docker compose -f docker-compose.pushrelay.yml --profile tls up -d
   ```

   With the `tls` profile, Caddy gets a certificate for the domain and serves the relay on
   ports 80 and 443. Without it, the relay listens on `127.0.0.1:8080`, for a proxy of your
   own with TLS.

3. On each Polythought server that should use it, set **Push relay** to
   `https://push.example.com`. The server registers with it as it next sends.

The image is `ghcr.io/lein3000zzz/polythought-pushrelay`, released with Polythought's other
images. It keeps its installations, with their keys, in one small file in the `/data`
volume: back it up. If it is lost, every server registers again by itself as it next sends.

### Its environment

| Variable | What it is | Default |
| --- | --- | --- |
| `PUSHRELAY_FCM_CREDENTIALS_FILE` | A file holding the service account's JSON key. Or `PUSHRELAY_FCM_CREDENTIALS`, the key itself. | |
| `PUSHRELAY_FCM_PROJECT` | The Firebase project, where the key does not name it. | the key's |
| `PUSHRELAY_SENDS_PER_MINUTE` | Alerts one server may send a minute. | `120` |
| `PUSHRELAY_SEND_BURST` | And at once. | `60` |
| `PUSHRELAY_REGISTRATIONS_PER_IP` | Registrations one address may make an hour, an IPv6 address counted by its /64. | `10` |
| `PUSHRELAY_REGISTRATIONS_PER_NETWORK` | Registrations one IPv6 /48 may make an hour, all its /64s together. | `30` |
| `PUSHRELAY_REGISTRATIONS_PER_HOUR` | Registrations of all addresses together, an hour. With a limit, someone holding many addresses can use it up and keep new servers out. | none |
| `PUSHRELAY_TRUSTED_PROXIES` | Address ranges of proxies whose `X-Forwarded-For` is trusted. | none; `172.16.0.0/12` in the Compose file |
| `PUSHRELAY_METRICS_TOKEN` | The Bearer token `/metrics` asks for. | none: open, but closed while `PUSHRELAY_TRUSTED_PROXIES` is set, as in the Compose file |
| `PUSHRELAY_ADDR` | Where it listens. | `:8080` |
| `PUSHRELAY_DATA` | Its file. | `/data/pushrelay.db` |
| `PUSHRELAY_LOG_FORMAT` | `text` or `json`. | `text` |

A server that never sends is dropped a day after it registers, and one that sends nothing
for 90 days is dropped then. A server registers again by itself as it next sends.

`GET /healthz` says whether it is well. `GET /metrics` gives Prometheus metrics:
registrations, sends by result, refused requests by reason, how long FCM takes to answer,
and how many installations there are. They never hold a token or an alert.

### How servers talk to it

A server registers with `POST /v1/register`, sent as `application/json`, and gets an
installation ID and a 32-byte key, shown once. Each alert is then a `POST /v1/push` with the phone's token, the sealed alert,
and how long it may wait, signed with the key: HMAC-SHA256 over the request, its time and a
random nonce, in `X-Relay-*` headers. The relay refuses a request whose signature is wrong,
whose time is more than 5 minutes from its own, or whose nonce it has seen before, and it
limits each installation's sends. It sends the alert to FCM as a high-priority data message,
never as a notification, so the app decrypts it before anything is shown. When FCM no longer
knows a token, the relay answers 410, and the server drops that phone. When FCM says a token
belongs to another Firebase project, the relay answers 422 and logs it, and the server keeps
the phone: that answer comes for every token when the relay's key is of the wrong project.
