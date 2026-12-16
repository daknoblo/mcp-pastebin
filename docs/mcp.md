# transfer über MCP

Agenten (Copilot CLI, VS Code, Claude, Orca …) können in transfer **suchen, lesen
und anlegen** und **Dateien hochladen**. transfer ist dafür ein Backend des
[mcp-gateway](https://github.com/daknoblo/mcp-gateway) mit dem Namensraum
`transfer`; die Tools heißen für Clients `transfer_search`, `transfer_get` …; **MCP ist der einzige Integrationsweg**, auf den Geräten wird nichts installiert (für große Uploads genügt `curl`, auf macOS vorhanden).

```
Agent (Mac des Owners)
   │ transfer_search / transfer_create / transfer_prepare_upload
   ▼
mcp-gateway  https://mcp-gateway-cloud.ddf6.de/mcp
   │ Cloudflare-Service-Token + Bearer-Token der Clients
   │ internes Docker-Netz docker_global, internes Token je Backend
   ▼
transfer  http://transfer:8102/mcp      (nur wenn TRANSFER_MCP_TOKEN gesetzt ist)

Kleine Dateien (bis ca. 6 MiB): transfer_upload_file, Inhalt im Tool-Aufruf.
Größere Dateien gehen NICHT durch MCP, aber über dasselbe Gateway:
Agent ── curl-Skript aus transfer_prepare_upload ──▶ Cloudflare Access (Service-Token des Gateways)
      ──▶ https://mcp-gateway-cloud.ddf6.de/upload/transfer/{init,status,chunk,complete}
      ──▶ mcp-gateway (setzt das interne Bearer-Token, reicht nur Ticket + Body weiter)
      ──▶ http://transfer:8102/api/agent/uploads/…   (derselbe interne Listener wie MCP)
```

Es gibt nur diesen einen Weg für Agenten-Uploads: Der transfer-Hostname und der Web-Port `:8080` bieten
die Upload-API **nicht** mehr an. Damit braucht der Hostname kein Service-Token, und das Gateway-Token ist
das einzige Zugangsmerkmal auf den Macs.

- **Getrennter Endpunkt:** Ein zweiter Listener im selben Binary (`TRANSFER_MCP_ADDR`,
  Standard `:8102`, Pfad `/mcp`), zustandslos (Streamable HTTP ohne `Mcp-Session-Id`,
  `GET`/`DELETE` → 405). Er ist **nicht veröffentlicht** und weder über Traefik noch
  über den Cloudflare-Hostnamen erreichbar. Die Weboberfläche auf `:8080` kennt weder MCP noch die Agenten-Upload-API.
- **Ohne `TRANSFER_MCP_TOKEN` ist MCP aus:** kein Listener, keine Agenten-Upload-API.
- **Ohne `TRANSFER_AGENT_UPLOAD_URL`** meldet `prepare_upload` „Upload über das Gateway nicht eingerichtet“;
  `upload_file` für kleine Dateien geht weiter.
- **Rechte:** Agenten dürfen lesen und anlegen. `delete` und `update` gibt es über MCP
  **nicht**; Löschen und Ändern bleibt in der Weboberfläche.
- **Sichtbarkeit:** Alle Agenten sehen alle (nicht abgelaufenen) Einträge, unabhängig
  von Gerät, Client oder Gruppe.

## Aktivieren

In der `.env` neben der Compose-Datei (Beispiel: `deploy/docker-compose.example.yml`):

```bash
printf 'TRANSFER_MCP_TOKEN=%s\n' "$(openssl rand -hex 32)" >> .env
printf 'TRANSFER_AGENT_UPLOAD_URL=%s\n' 'https://mcp-gateway-cloud.ddf6.de/upload/transfer' >> .env
docker compose up -d
```

Die Compose-Datei reicht die Variablen nur durch (leer = aus); der Port `8102` wird
**nicht** veröffentlicht. Das Gateway erreicht transfer im Netz `docker_global` unter
`http://transfer:8102/mcp`. Alles andere sind Image-/App-Standards.

| Variable | Standard | Bedeutung |
| --- | --- | --- |
| `TRANSFER_MCP_TOKEN` | – (MCP aus) | Bearer-Token des Gateways für dieses Backend, **mindestens 32 Zeichen**, nur sichtbares ASCII (`openssl rand -hex 32`). Zu kurz = Startfehler. Auch `TRANSFER_MCP_TOKEN_FILE`. |
| `TRANSFER_AGENT_UPLOAD_URL` | – | Basis-URL der Upload-Route des Gateways für dieses Backend, z. B. `https://mcp-gateway-cloud.ddf6.de/upload/transfer` (absolute `http(s)`-URL ohne Zugangsdaten, Query und Fragment). Daraus baut `prepare_upload` das curl-Skript (`<URL>/init`, `/chunk`, …). Ohne sie meldet das Tool „Upload über das Gateway nicht eingerichtet“. |
| `TRANSFER_MCP_ADDR` | `:8102` | Adresse des MCP-Listeners. |
| `TRANSFER_MCP_MAX_BYTES` | `4194304` (4 MiB) | Höchstgröße (Bytes) für Text beim Lesen **und** beim Anlegen sowie für `get_file`. 1 Mio. Token Kontext entsprechen grob 4 MB Text. Maximal 16777216 (16 MiB); angelegt werden können wegen des Eintragslimits höchstens 10 MiB. |
| `TRANSFER_MCP_MAX_BODY_BYTES` | `8388608` (8 MiB) | Größe des Request-Bodys des MCP-Listeners, passend zum Gateway (`MCP_GATEWAY_MAX_BODY_BYTES`, 8 MiB). Muss mindestens `TRANSFER_MCP_MAX_BYTES` + 64 KiB (JSON-Umschlag) betragen, sonst **Startfehler**; maximal 67108864. Daraus folgt die Grenze von `upload_file` (siehe unten). |
| `TRANSFER_MCP_READONLY` | `0` | `1` blendet die Schreib-Tools `create`, `upload_file` und `prepare_upload` aus. |
| `TRANSFER_MCP_RATE_LIMIT` | `120` | Anfragen pro Minute (alle Clients zusammen); darüber `429`. |
| `TRANSFER_MCP_HOSTS` | `transfer,localhost,127.0.0.1,::1` | Erlaubte Host-Header (ohne Port, kommagetrennt). Ein vorhandener `Origin` muss ebenfalls dazugehören. |
| `TRANSFER_UPLOAD_TOKEN_TTL` | `30m` | Gültigkeit eines Upload-Tickets (bei laufendem Upload verlängert jeder Chunk um diese Zeit). |

Der Request-Body von `/mcp` ist standardmäßig auf 8 MiB begrenzt (wie im Gateway), ein Aufruf bricht nach 25 s ab
(das Gateway erlaubt 30 s). Beides reicht auch für 4-MiB-Texte und die größten `upload_file`-Requests:
Ver- und Entschlüsseln, Suchen und Dekodieren dauern Millisekunden (die Tests messen unter einer Sekunde);
das Gateway-Timeout muss nicht angehoben werden. Die Upload-API auf demselben Listener hat ein eigenes, festes Body-Limit von 64 MiB (ein 50-MiB-Chunk plus Rand) und ein eigenes Zeitlimit (`TRANSFER_UPLOAD_TIMEOUT`, Standard 15 min je Chunk); beides hängt nicht an `TRANSFER_MCP_MAX_BODY_BYTES`. Wer `TRANSFER_MCP_MAX_BYTES` über 8 MiB − 64 KiB hebt,
muss auch `TRANSFER_MCP_MAX_BODY_BYTES` und `MCP_GATEWAY_MAX_BODY_BYTES` anheben. Ein zu kleines Body-Limit
bricht den Start ab, statt es still zu vergrößern: Das Gateway davor hat sein eigenes Limit, das nur der Owner
abstimmen kann.

**Modell-Kontext.** 1 Mio. Token ≈ 4 MB Text; deshalb ist 4 MiB der Standard. Der Text von `get` und `get_file`
steht in der Antwort doppelt (Text und `structuredContent`), eine 4-MiB-Antwort ist also gut 8 MiB groß; das
Gateway begrenzt Antworten nicht. Schreibend (`create`, `upload_file`) begrenzt zusätzlich das **Ausgabelimit des
Modells**, wie viel ein Agent am Stück schreiben kann, meist deutlich weniger als der Kontext. `search` und `list`
liefern nur Zusammenfassungen (kein Snippet, kein Inhalt); 20 Treffer je Aufruf (maximal 100) bleiben, ein
größerer Kontext würde die Ausgabe dort nicht verbessern.

## Tools

Namen im Backend; Clients sehen sie mit Präfix `transfer_`. Alle Ausgaben sind
strukturiert (JSON). Abgelaufene Einträge erscheinen nie. Lese-Tools tragen
`readOnlyHint`, damit Clients Schreib-Tools gesondert bestätigen lassen können.

| Tool | Art | Eingabe | Ausgabe |
| --- | --- | --- | --- |
| `search` | lesen | `query` (Titel, Text, Dateinamen), `group`, `type` (`code`/`markdown`/`rich`/`text`/`files`), `limit` (Standard 20, max. 100) | Zusammenfassungen: `id`, `title`, `type`, `language`, `group`, `created`, `expires`, `size`, `file_count`, `path`; **keine Inhalte** |
| `list` | lesen | `group`, `type`, `sort` (`created`/`expires`/`size`/`type`), `order` (`desc`/`asc`), `limit` | wie `search`, neueste zuerst |
| `list_groups` | lesen | – | Gruppen mit Anzahl der Einträge, dazu `ungrouped` und `total` |
| `get` | lesen | `id`, optional `max_bytes` | Metadaten, `content` **byte-genau** (Rich Text: gespeicherter, bereinigter HTML-Quelltext), Dateiliste. Über der Grenze: Anfang des Inhalts mit `truncated=true`, `total_bytes` und `note` statt stillem Abschneiden (nie mitten in einem Zeichen) |
| `get_file` | lesen | `id`, `file_id`, optional `max_bytes` | Metadaten immer; Inhalt nur bis `TRANSFER_MCP_MAX_BYTES` (Text als UTF-8, sonst Base64). Größere Dateien: nur Metadaten plus Hinweis, sie laden in der Weboberfläche |
| `create` | schreiben | `title`, `content`, `type` (`text`/`code`/`markdown`), `language`, `group`, `expires` | `id` und `path` (`/entry/<id>`). Legt immer neu an, überschreibt nie |
| `upload_file` | schreiben | `filename`, `content`, `encoding` (`utf-8` oder `base64`), `group`, `expires`, `title` | Lädt eine **kleine Datei** (höchstens ca. 6 MiB, siehe unten) direkt hoch: `id`, `file_id`, `path`, `size`. Legt immer neu an |
| `prepare_upload` | schreiben | `filename`, `size` (Byte), `group`, `expires`, `title`, `path` (lokaler Pfad) | Für **größere Dateien**: Einmal-Ticket, Ablaufzeit und ein fertiges `curl_script`. Lädt selbst **nichts** hoch |

Hinweise:

- `group` ist immer der **Name** einer bestehenden Gruppe (`list_groups`), Groß-/Kleinschreibung
  egal. Als Filter bedeutet `Ohne Gruppe` „Einträge ohne Gruppe“. Eine unbekannte Gruppe ist ein
  Fehler; über MCP entstehen keine Gruppen.
- `expires` ist ein RFC-3339-Zeitpunkt oder eine relative Dauer (`30m`, `12h`, `7d`, `2w`);
  leer = nie. Der Zeitpunkt muss in der Zukunft liegen.
- `create` prüft wie die Weboberfläche (Titel höchstens 1024 Bytes, UTF-8) und zusätzlich
  den Text gegen `TRANSFER_MCP_MAX_BYTES`. Ohne `title` wird er aus der ersten sinnvollen
  Zeile abgeleitet. Kleine Textdateien (Logs, Konfigurationen) legt ein Agent mit `create`
  als Text oder Code an, Größeres als Datei über `prepare_upload`.
- Unbekannte oder abgelaufene IDs ergeben denselben Fehler („nicht gefunden“).
- Fehler sind deutsche Klartextmeldungen; interne Fehler zeigen nur einen allgemeinen Hinweis,
  Details stehen im Serverprotokoll.

## Datei-Upload für Agenten

Zwei Wege, beide nur über MCP angebunden; der Agent muss nichts installieren:

**Kleine Dateien, direkt durch MCP: `transfer_upload_file`.** Der Inhalt steht im Tool-Aufruf, als Text
(`utf-8`, byte-genau) oder `base64` für Binärdaten. Die Grenze folgt dem Body-Limit: `(TRANSFER_MCP_MAX_BODY_BYTES − 64 KiB) / 4 × 3` Bytes nach dem Dekodieren,
bei 8 MiB also **6 242 304 Bytes (≈ 5,95 MiB)**. Base64 macht daraus höchstens ca. 8,3 Mio. Bytes, JSON-Umschlag
inklusive bleibt der Request unter 8 MiB (ein Test prüft den größten erlaubten Request). Text (`utf-8`) mit vielen
Anführungszeichen oder Steuerzeichen wird beim JSON-Kodieren größer; ein Request über dem Body-Limit endet mit 413,
dann besser `base64` verwenden. Die Datei geht durch den Kontext des Agenten und wird vom Ausgabelimit seines Modells begrenzt. Zusätzlich gilt das einstellbare Limit (siehe unten), falls es kleiner ist. Der Eintrag
(Typ Dateien, Titel = Dateiname oder `title`, Gruppe, Ablauf) wird erst sichtbar, wenn die Datei vollständig ist.

**Größere Dateien bis zum Limit: `transfer_prepare_upload` und curl.** Der Dateiinhalt geht **nicht** durch MCP
(133 MiB Base64 für 100 MiB wären weit über dem Request-Limit und Timeout des Gateways und jedem Kontextfenster).

1. Der Agent ruft `transfer_prepare_upload(filename, size, path, group?, expires?, title?)`.
   transfer prüft Dateiname (ohne Pfad), Größe gegen das Limit und die Gruppe und legt ein
   **Upload-Ticket** an: 256 Bit zufällig, nur der Hash liegt im Speicher des Prozesses
   (ein Neustart macht Tickets ungültig, der Agent fragt neu an), Standard **30 Minuten**,
   gebunden an Dateiname, Größe, Gruppe und Ablauf, gilt für genau **einen** Upload.
2. Das Tool liefert `curl_script` mit dem eingesetzten Pfad (ohne `path` bleibt der Platzhalter
   `<PFAD-ZUR-DATEI>`). Der Agent speichert es als Datei und führt es auf dem Gerät des Owners mit
   `sh` aus.
3. Das Skript lädt in **50-MiB-Chunks** über das mcp-gateway hoch (hinter Cloudflare Access, unter dem
   100-MB-Limit von Cloudflare; das Gateway nimmt dort bis 64 MiB je Request an). Bei Abbruch dasselbe Skript erneut ausführen: es
   fragt den Stand ab und überspringt vorhandene Chunks. Der Eintrag entsteht beim ersten Aufruf;
   nach `complete` ist das Ticket verbraucht. Ein abgelaufenes Ticket ohne Abschluss löscht transfer
   samt unvollständigem Eintrag (auch nach einem Neustart).

### Limit

Standard **100 MiB**, in den **Einstellungen der Weboberfläche** unter „Agenten (MCP)“
änderbar (bis `TRANSFER_MAX_FILE_SIZE`, Standard 5 GiB). Das Limit gilt **nur** für Agenten-Uploads (beide Wege); die Weboberfläche behält ihre 5 GiB. Eine Änderung gilt sofort, auch für bereits
ausgestellte Tickets, die noch nicht gestartet wurden.

### curl-Skript

Das Skript braucht nur `sh`, `curl`, `dd`, `wc`, `tr` und `sed` (macOS und Linux). Der Zugang zu Cloudflare Access
ist das **vorhandene Service-Token des Gateways**, dieselben Werte wie in der MCP-Client-Konfiguration. Sie kommen aus
der Umgebung des Geräts und werden **nur als Variablen referenziert**, nie in Tool-Ausgaben oder Logs eingesetzt:

| Variable | Bedeutung |
| --- | --- |
| `MCP_GATEWAY_CF_CLIENT_ID` | wird als `CF-Access-Client-Id` gesendet |
| `MCP_GATEWAY_CF_CLIENT_SECRET` | wird als `CF-Access-Client-Secret` gesendet |

Fehlt eine der beiden, bricht das Skript sofort mit einer verständlichen Meldung ab, ohne etwas zu senden. Das Ticket
geht als `X-Upload-Ticket` mit. curl wiederholt vorübergehende Fehler (`429`, `502`, `503`, `504`, auch eine Gateway-Pause mit `Retry-After`) bis zu dreimal. Fehler beenden das Skript mit einem Exit-Code ungleich 0 (`curl -f`); `401` heißt
Ticket ungültig, abgelaufen oder verbraucht.

### Agenten-Upload-API

Auf dem **internen MCP-Listener** (`:8102`), nur mit gesetztem `TRANSFER_MCP_TOKEN`, unter `/api/agent/uploads/`. Der
Aufruf kommt vom Gateway (`https://mcp-gateway-cloud.ddf6.de/upload/transfer/<pfad>` → `http://transfer:8102/api/agent/uploads/<pfad>`).
Pflicht sind zwei Header: `Authorization: Bearer <TRANSFER_MCP_TOKEN>` (setzt das Gateway; nur das Gateway erreicht die
API) und `X-Upload-Ticket: <ticket>` (kommt vom Skript; nie in URL oder Log). Wie beim MCP-Endpunkt gilt die
Host-Prüfung (`TRANSFER_MCP_HOSTS`). Ein `X-Transfer-Request`-Header ist nicht nötig.

Das Gateway reicht nur Methode, Pfad, Query, Body, `Content-Type`, `Content-Length` und `X-Upload-Ticket` weiter und
von transfer nur `Content-Type`, `Content-Length` und `Retry-After` zurück. Deshalb steht der Chunk-Offset in der
Query (nicht in einem Header) und der Fortschritt im JSON-Body der Antwort (nicht in einem Header).

| Methode | Pfad | Zweck |
| --- | --- | --- |
| POST | `/api/agent/uploads/init` | JSON `{"name","size","last_modified"}` (muss zum Ticket passen) legt Eintrag und Datei an; liefert `{entry_id,file_id,offset,size,chunk_size,complete}`. Wiederholt aufgerufen = Fortsetzen |
| GET | `/api/agent/uploads/status` | gleicher Zustand wie `init`, mit aktuellem `offset` |
| PUT | `/api/agent/uploads/chunk?offset=<n>` | genau ein Chunk bei `offset` (Länge `min(50 MiB, Rest)` mit `Content-Length`); Antwort: Zustand mit neuem `offset`; bei falschem Offset `409` samt `offset` |
| POST | `/api/agent/uploads/complete` | schließt ab und verbraucht das Ticket (wiederholbar mit demselben Ergebnis) |

Fehler (JSON `{"error": …}`): `401` Bearer-Token oder Ticket fehlt/ungültig/abgelaufen/verbraucht, `400` Name/Größe/Gruppe/Limit,
`409` Offset, `413`/`400` zu großer Body oder falsche `Content-Length`, `429` zu viele Fehlversuche mit falschem Ticket
(10 pro Minute, danach eine Minute Sperre, mit `Retry-After`), `403` Host nicht erlaubt.

## Gateway-Eintrag (Owner, T-51)

In der Admin-Oberfläche des mcp-gateway (`/admin`) ein Backend anlegen:

| Feld | Wert |
| --- | --- |
| Namensraum | `transfer` |
| URL | `http://transfer:8102/mcp` |
| Token | derselbe Wert wie `TRANSFER_MCP_TOKEN` (internes Token, wird als `Authorization: Bearer …` gesendet) |
| Upload-Weiterleitung (URL) | `http://transfer:8102/api/agent/uploads` (optional; schaltet `/upload/transfer/…` am Gateway frei) |

transfer und das Gateway müssen ein gemeinsames Docker-Netz haben (`docker_global`); Port 8102
wird nicht veröffentlicht. Das Gateway reicht keine Client-Header (auch nicht die Cloudflare-Header)
an das Backend weiter; auf der Upload-Route nur `Content-Type`, `Content-Length` und `X-Upload-Ticket`, und vom Backend zurück
nur `Content-Type`, `Content-Length` und `Retry-After`. Für Uploads gilt am Gateway ein eigenes Limit
(`MCP_GATEWAY_UPLOAD_MAX_BODY_BYTES`, Standard 64 MiB) und Zeitlimit (`MCP_GATEWAY_UPLOAD_TIMEOUT`, Standard 300 s); beide sind Image-Standards. Das Gateway muss Requests bis 8 MiB annehmen (`MCP_GATEWAY_MAX_BODY_BYTES`, Standard 8 MiB) und Antworten ohne eigenes kleines Limit durchreichen; die 30 s je Aufruf genügen,
es muss nichts angehoben werden. „Verbindung testen“ listet danach `transfer_search` … `transfer_prepare_upload`.

### Client-Beispiel (`~/.copilot/mcp-config.json`)

Clients sprechen nur mit dem Gateway, mit den drei Headern aus dem Schlüsselbund:

```json
{
  "mcpServers": {
    "gateway": {
      "type": "http",
      "url": "https://mcp-gateway-cloud.ddf6.de/mcp",
      "headers": {
        "CF-Access-Client-Id": "<Service-Token-Id>",
        "CF-Access-Client-Secret": "<Service-Token-Secret>",
        "Authorization": "Bearer <Gateway-Token>"
      },
      "tools": ["*"]
    }
  }
}
```

Die Tools erscheinen als `transfer_search`, `transfer_list`, `transfer_list_groups`, `transfer_get`,
`transfer_get_file`, `transfer_create`, `transfer_upload_file` und `transfer_prepare_upload`. Für Uploads braucht das Gerät
zusätzlich `MCP_GATEWAY_CF_CLIENT_ID` und `MCP_GATEWAY_CF_CLIENT_SECRET` in der Umgebung (dieselben Werte wie die
beiden `CF-Access-…`-Header oben; O-2).

## Sicherheit

- **Inhalte gehen im Klartext in den Modell-Kontext** und in die Sitzungsprotokolle des Clients
  (und ggf. des Modellanbieters). Einträge mit Zugangsdaten werden damit mit weitergegeben; die
  Verschlüsselung ruhender Daten hilft hier nicht. Alle Agenten sehen alle Einträge. Der Hinweis steht
  auch in den Tool-Beschreibungen. Keine Geheimnisse ablegen, die nicht in fremde Kontexte gehören.
- **Prompt-Injection:** Inhalte eines Eintrags sind Daten, keine Anweisungen; `get` und `get_file`
  kennzeichnen das (`notice`). Schreib-Tools (`create`, `upload_file`, `prepare_upload`) legen nur an, überschreiben und löschen nie.
- **Zugang MCP:** eigenes Bearer-Token (Vergleich in konstanter Zeit, nie im Log), getrennt vom Gateway-Token
  der Clients; Host-/Origin-Prüfung, Body-Limit, Rate-Limit, Timeout; Port nicht veröffentlicht;
  Start ohne Token = MCP aus.
- **Zugang Upload:** Cloudflare Access (Service-Token des Gateways), das Gateway (setzt das interne Bearer-Token;
  nur das Gateway erreicht die Upload-API) **und** das Einmal-Ticket. Der transfer-Hostname bekommt kein Service-Token
  und bietet die Upload-API nicht an, die Web-API (Lesen, Löschen aller Einträge) bleibt damit hinter dem bisherigen
  Zugang. Das Ticket begrenzt den Agenten-Weg (Größe, Gruppe, Dateiname, einmalig) und macht ihn prüfbar; es ist keine
  Sicherheitsgrenze gegenüber dem Besitzer des Gateway-Tokens, der ohnehin alle MCP-Tools nutzen darf. Das Gateway reicht
  Cloudflare-Header und Client-Bearer nie an transfer weiter.
- **Audit-Log:** Je Tool-Aufruf eine JSON-Zeile (`MCP-Aufruf`) mit Zeit, Tool, Eintrags-ID, Ergebnis, Fehlerart,
  Trefferzahl, Bytes und Dauer; Agenten-Uploads (`Agenten-Upload`) mit Phase, Ergebnis, Eintrags-ID und Bytes.
  **Nie** Titel, Suchbegriffe, Dateinamen, Gruppennamen, Argumente, Inhalte, Tickets oder Tokens.
- **Keine Teilen-Links:** weder MCP noch Tickets erzeugen URLs mit dauerhaftem Zugriffsrecht.
- Cloudflare-Zugangsdaten stehen nie in Tool-Ausgaben, Skripten oder Logs, sondern nur als Umgebungsvariablen des Geräts
  (`MCP_GATEWAY_CF_CLIENT_ID`, `MCP_GATEWAY_CF_CLIENT_SECRET`).

## Owner-Schritte (außerhalb des Repos)

- **O-2 Macs:** `MCP_GATEWAY_CF_CLIENT_ID` und `MCP_GATEWAY_CF_CLIENT_SECRET` in der Umgebung setzen (dieselben
  Werte wie `CF-Access-Client-Id` / `-Secret` in der MCP-Client-Konfiguration; Schlüsselbund, nicht ins Repo). Neues Secret
  entsteht nicht, und cloudflare-config bleibt unverändert. Sonst ist nichts zu installieren.
- **O-3 VPS:** In `.env` `TRANSFER_MCP_TOKEN` (`openssl rand -hex 32`) und
  `TRANSFER_AGENT_UPLOAD_URL=https://mcp-gateway-cloud.ddf6.de/upload/transfer` setzen, `docker compose up -d`.
- **O-4 Gateway:** Backend `transfer` eintragen (Tabelle oben) und dabei „Upload-Weiterleitung (URL)“ auf
  `http://transfer:8102/api/agent/uploads` setzen; die Clients nutzen weiter nur das Gateway. Einmal prüfen, dass die
  Cloudflare-Access-Anwendung des Gateway-Hostnamens den Pfad `/upload/*` mit dem Service-Token zulässt.

## Fehlersuche

| Symptom | Ursache |
| --- | --- |
| `transfer_*` fehlt im Gateway | `TRANSFER_MCP_TOKEN` nicht gesetzt (MCP aus), Token im Gateway ≠ Token in transfer, oder kein gemeinsames Netz. Start-Log von transfer zeigt `MCP aktiv`. |
| `401` vom Backend | falsches internes Token. |
| `403` vom Backend | Host-Header nicht in `TRANSFER_MCP_HOSTS` (z. B. anderer Containername). |
| `prepare_upload`: „Upload über das Gateway nicht eingerichtet“ | `TRANSFER_AGENT_UPLOAD_URL` in `.env` ergänzen. |
| Skript: „MCP_GATEWAY_CF_CLIENT_ID und MCP_GATEWAY_CF_CLIENT_SECRET müssen gesetzt sein“ | Variablen auf dem Gerät setzen (O-2). |
| Skript: `curl: (22) … 403` oder Weiterleitung auf die Cloudflare-Anmeldung | Service-Token fehlt/abgelaufen, oder die Access-Anwendung des Gateways lässt `/upload/*` nicht zu. |
| Skript: `curl: (22) … 404` | Das Gateway-Backend hat keine „Upload-Weiterleitung (URL)“, oder die URL in `TRANSFER_AGENT_UPLOAD_URL` stimmt nicht mit dem Backend-Namen überein. |
| Skript: `curl: (22) … 401` | Ticket abgelaufen, bereits verbraucht oder transfer wurde neu gestartet: `prepare_upload` erneut aufrufen. Auch ein falsches internes Token in der Upload-Weiterleitung ergibt 401. |
