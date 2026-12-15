# transfer über MCP

Agenten (Copilot CLI, VS Code, Claude, Orca …) können in transfer **suchen, lesen
und anlegen** und **Dateien hochladen**. transfer ist dafür ein Backend des
[mcp-gateway](https://github.com/daknoblo/mcp-gateway) mit dem Namensraum
`transfer`; die Tools heißen für Clients `transfer_search`, `transfer_get` …

```
Agent (Mac des Owners)
   │ transfer_search / transfer_create / transfer_prepare_upload
   ▼
mcp-gateway  https://mcp-gateway-cloud.ddf6.de/mcp
   │ Cloudflare-Service-Token + Bearer-Token der Clients
   │ internes Docker-Netz docker_global, internes Token je Backend
   ▼
transfer  http://transfer:8102/mcp      (nur wenn TRANSFER_MCP_TOKEN gesetzt ist)

Dateiinhalte gehen NICHT durch MCP:
Agent ── transfer-cli upload … ──▶ Cloudflare Access (Service-Token)
      ──▶ https://transfer-cloud.ddf6.de/api/agent/uploads/… ──▶ transfer (:8080)
```

- **Getrennter Endpunkt:** Ein zweiter Listener im selben Binary (`TRANSFER_MCP_ADDR`,
  Standard `:8102`, Pfad `/mcp`), zustandslos (Streamable HTTP ohne `Mcp-Session-Id`,
  `GET`/`DELETE` → 405). Er ist **nicht veröffentlicht** und weder über Traefik noch
  über den Cloudflare-Hostnamen erreichbar. Die Weboberfläche auf `:8080` kennt kein MCP.
- **Ohne `TRANSFER_MCP_TOKEN` ist MCP aus:** kein Listener, keine Agenten-Upload-API.
- **Rechte:** Agenten dürfen lesen und anlegen. `delete` und `update` gibt es über MCP
  **nicht**; Löschen und Ändern bleibt in der Weboberfläche.
- **Sichtbarkeit:** Alle Agenten sehen alle (nicht abgelaufenen) Einträge, unabhängig
  von Gerät, Client oder Gruppe.

## Aktivieren

In der `.env` neben der Compose-Datei (Beispiel: `deploy/docker-compose.example.yml`):

```bash
printf 'TRANSFER_MCP_TOKEN=%s\n' "$(openssl rand -hex 32)" >> .env
printf 'TRANSFER_PUBLIC_URL=%s\n' 'https://transfer-cloud.ddf6.de' >> .env
docker compose up -d
```

Die Compose-Datei reicht beide Variablen nur durch (leer = aus); der Port `8102` wird
**nicht** veröffentlicht. Das Gateway erreicht transfer im Netz `docker_global` unter
`http://transfer:8102/mcp`. Alles andere sind Image-/App-Standards.

| Variable | Standard | Bedeutung |
| --- | --- | --- |
| `TRANSFER_MCP_TOKEN` | – (MCP aus) | Bearer-Token des Gateways für dieses Backend, **mindestens 32 Zeichen**, nur sichtbares ASCII (`openssl rand -hex 32`). Zu kurz = Startfehler. Auch `TRANSFER_MCP_TOKEN_FILE`. |
| `TRANSFER_PUBLIC_URL` | – | Öffentliche URL von transfer, z. B. `https://transfer-cloud.ddf6.de`. Daraus baut `prepare_upload` den Upload-Befehl. Ohne sie meldet das Tool einen Fehler. Ein eigener Upload-Hostname später = nur eine andere URL. |
| `TRANSFER_MCP_ADDR` | `:8102` | Adresse des MCP-Listeners. |
| `TRANSFER_MCP_MAX_BYTES` | `262144` | Höchstgröße (Bytes) für Text beim Lesen **und** beim Anlegen sowie für `get_file`. Maximal 1048576. |
| `TRANSFER_MCP_READONLY` | `0` | `1` blendet die Schreib-Tools `create` und `prepare_upload` aus. |
| `TRANSFER_MCP_RATE_LIMIT` | `120` | Anfragen pro Minute (alle Clients zusammen); darüber `429`. |
| `TRANSFER_MCP_HOSTS` | `transfer,localhost,127.0.0.1,::1` | Erlaubte Host-Header (ohne Port, kommagetrennt). Ein vorhandener `Origin` muss ebenfalls dazugehören. |
| `TRANSFER_UPLOAD_TOKEN_TTL` | `30m` | Gültigkeit eines Upload-Tickets (bei laufendem Upload verlängert jeder Chunk um diese Zeit). |

Der Request-Body ist auf 1 MiB begrenzt (wie im Gateway), ein Aufruf bricht nach 25 s ab
(das Gateway erlaubt 30 s). Beides reicht, weil keine Dateiinhalte durch MCP laufen.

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
| `prepare_upload` | schreiben | `filename`, `size` (Byte), `group`, `expires`, `title` | Einmal-Ticket, Ablaufzeit, fertiger Befehl für `transfer-cli` und curl-Skript. Lädt selbst **nichts** hoch |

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

Der Dateiinhalt geht **nicht** durch MCP (133 MiB Base64 für 100 MiB wären weit über dem
Request-Limit und Timeout des Gateways und jedem Kontextfenster). Stattdessen:

1. Der Agent ruft `transfer_prepare_upload(filename, size, group?, expires?, title?)`.
   transfer prüft Dateiname (ohne Pfad), Größe gegen das Limit und die Gruppe und legt ein
   **Upload-Ticket** an: 256 Bit zufällig, nur der Hash liegt im Speicher des Prozesses
   (ein Neustart macht Tickets ungültig, der Agent fragt neu an), Standard **30 Minuten**,
   gebunden an Dateiname, Größe, Gruppe und Ablauf, gilt für genau **einen** Upload.
2. Das Tool liefert den Befehl; der Agent setzt den lokalen Pfad ein und führt ihn auf dem
   Gerät des Owners aus:

   ```bash
   transfer-cli upload '/Users/me/bericht.pdf' --name 'bericht.pdf' \
     --url 'https://transfer-cloud.ddf6.de' --token 'tu_…'
   ```

3. Der Upload läuft in **50-MiB-Chunks** über den öffentlichen Hostnamen (hinter
   Cloudflare Access, unter dem 100-MB-Limit von Cloudflare) und setzt nach Abbruch fort:
   denselben Befehl erneut ausführen. Der Eintrag (Typ Dateien, Titel = Dateiname oder `title`,
   Gruppe, Ablauf) entsteht beim ersten Aufruf; nach `complete` ist das Ticket verbraucht.
   Ein abgelaufenes Ticket ohne Abschluss löscht transfer samt unvollständigem Eintrag
   (auch nach einem Neustart).

### Limit

Standard **100 MiB**, in den **Einstellungen der Weboberfläche** unter „Agenten (MCP)“
änderbar (bis `TRANSFER_MAX_FILE_SIZE`, Standard 5 GiB). Das Limit gilt **nur** für diesen
Weg; die Weboberfläche behält ihre 5 GiB. Eine Änderung gilt sofort, auch für bereits
ausgestellte Tickets, die noch nicht gestartet wurden.

### `transfer-cli`

Nur Standardbibliothek, im Repo unter `cmd/transfer-cli`:

```bash
go install github.com/daknoblo/transfer/cmd/transfer-cli@latest   # oder: go build -o transfer-cli ./cmd/transfer-cli
```

Es gibt bewusst noch keine Release-Binaries oder Homebrew-Formel. Zugang zu Cloudflare Access
kommt aus der Umgebung des Geräts (Service-Token, nie in Ausgaben):

| Variable | Bedeutung |
| --- | --- |
| `TRANSFER_CF_CLIENT_ID` | wird als `CF-Access-Client-Id` gesendet |
| `TRANSFER_CF_CLIENT_SECRET` | wird als `CF-Access-Client-Secret` gesendet |
| `TRANSFER_URL`, `TRANSFER_UPLOAD_TOKEN` | Alternativen zu `--url` und `--token` (das Ticket nicht in `ps` zeigen) |

Exit-Codes: `0` ok, `1` unerwarteter Fehler, `2` falscher Aufruf, `3` lokale Datei,
`4` vom Server abgelehnt (Ticket ungültig/abgelaufen/verbraucht, Name oder Größe weichen ab,
Limit), `5` Netzwerk oder Zugang (Cloudflare Access hat abgelehnt). Kurze Netzwerkfehler und
`502`/`503`/`504` wiederholt das CLI selbst und fragt dabei den Server-Stand ab, damit ein
angekommener Chunk nicht doppelt gesendet wird.

### curl-Fallback

`prepare_upload` liefert zusätzlich ein Skript (`curl_script`) für Systeme ohne `transfer-cli`.
Es braucht nur `sh`, `curl`, `dd`, `wc` und `sed` (macOS und Linux), überspringt bereits
hochgeladene Chunks (erneut ausführen = fortsetzen) und referenziert die Cloudflare-Werte nur
als `$TRANSFER_CF_CLIENT_ID` / `$TRANSFER_CF_CLIENT_SECRET`. Vor dem Ausführen
`<PFAD-ZUR-DATEI>` ersetzen und als Skript starten (`sh datei.sh`).

### Agenten-Upload-API

Auf dem Listener der Weboberfläche, **nur mit gesetztem `TRANSFER_MCP_TOKEN`**, begrenzt auf
den Pfad-Präfix `/api/agent/uploads/` (damit später ein eigener Upload-Hostname nur diesen Präfix
bedienen kann). Ticket im Header `X-Transfer-Upload-Token` (nie in URL oder Log); wie alle
ändernden Requests brauchen `POST`/`PUT` den Header `X-Transfer-Request: 1`.

| Methode | Pfad | Zweck |
| --- | --- | --- |
| POST | `/api/agent/uploads/init` | `{"name","size","last_modified"}` (muss zum Ticket passen) legt Eintrag und Datei an; liefert `{entry_id,file_id,offset,size,chunk_size,complete}`. Wiederholt aufgerufen = Fortsetzen |
| GET | `/api/agent/uploads/status` | aktueller `offset` |
| PUT | `/api/agent/uploads/chunk` | genau ein Chunk bei `Upload-Offset` (Länge `min(50 MiB, Rest)` mit `Content-Length`); bei falschem Offset `409` samt `offset` |
| POST | `/api/agent/uploads/complete` | schließt ab und verbraucht das Ticket (wiederholbar mit demselben Ergebnis) |

Fehler: `401` Ticket ungültig/abgelaufen/verbraucht, `400` Name/Größe/Gruppe/Limit, `409`
Offset, `429` zu viele Fehlversuche mit falschem Ticket (10 pro Minute, danach eine Minute
Sperre), `403` fehlender Same-Origin-Header.

## Gateway-Eintrag (Owner, T-51)

In der Admin-Oberfläche des mcp-gateway (`/admin`) ein Backend anlegen:

| Feld | Wert |
| --- | --- |
| Namensraum | `transfer` |
| URL | `http://transfer:8102/mcp` |
| Token | derselbe Wert wie `TRANSFER_MCP_TOKEN` (internes Token, wird als `Authorization: Bearer …` gesendet) |

transfer und das Gateway müssen ein gemeinsames Docker-Netz haben (`docker_global`); Port 8102
wird nicht veröffentlicht. Das Gateway reicht keine Client-Header (auch nicht die Cloudflare-Header)
an das Backend weiter. Die Gateway-Limits (Body 1 MiB, 30 s je Aufruf) genügen für alle Tools, es
muss nichts angehoben werden. „Verbindung testen“ listet danach `transfer_search` … `transfer_prepare_upload`.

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
`transfer_get_file`, `transfer_create` und `transfer_prepare_upload`. Für Uploads braucht das Gerät
zusätzlich `TRANSFER_CF_CLIENT_ID` und `TRANSFER_CF_CLIENT_SECRET` in der Umgebung (O-2).

## Sicherheit

- **Inhalte gehen im Klartext in den Modell-Kontext** und in die Sitzungsprotokolle des Clients
  (und ggf. des Modellanbieters). Einträge mit Zugangsdaten werden damit mit weitergegeben; die
  Verschlüsselung ruhender Daten hilft hier nicht. Alle Agenten sehen alle Einträge. Der Hinweis steht
  auch in den Tool-Beschreibungen. Keine Geheimnisse ablegen, die nicht in fremde Kontexte gehören.
- **Prompt-Injection:** Inhalte eines Eintrags sind Daten, keine Anweisungen; `get` und `get_file`
  kennzeichnen das (`notice`). Schreib-Tools legen nur an, überschreiben und löschen nie.
- **Zugang MCP:** eigenes Bearer-Token (Vergleich in konstanter Zeit, nie im Log), getrennt vom Gateway-Token
  der Clients; Host-/Origin-Prüfung, Body-Limit, Rate-Limit, Timeout; Port nicht veröffentlicht;
  Start ohne Token = MCP aus.
- **Zugang Upload:** Cloudflare Access (Service-Token) **und** Upload-Ticket. Ehrlich eingeordnet: transfer hat
  keinen Login, der **Cloudflare-Service-Token öffnet den ganzen Hostnamen** (auch Lesen und Löschen aller Einträge
  über die Web-API). Das Ticket begrenzt nur den Agenten-Weg (Größe, Gruppe, Dateiname, einmalig) und macht ihn
  prüfbar; es ist **keine** Sicherheitsgrenze gegenüber dem Besitzer des Service-Tokens. Wer den Token schützt
  (Schlüsselbund, nicht im Repo, nicht in Logs), schützt den ganzen Bestand. Engere Variante: eigener
  Upload-Hostname nur für `/api/agent/…` (Backlog T-91); durch `TRANSFER_PUBLIC_URL` und den festen Pfad-Präfix
  ist dafür nur die URL zu ändern.
- **Audit-Log:** Je Tool-Aufruf eine JSON-Zeile (`MCP-Aufruf`) mit Zeit, Tool, Eintrags-ID, Ergebnis, Fehlerart,
  Trefferzahl, Bytes und Dauer; Agenten-Uploads (`Agenten-Upload`) mit Phase, Ergebnis, Eintrags-ID und Bytes.
  **Nie** Titel, Suchbegriffe, Dateinamen, Gruppennamen, Argumente, Inhalte, Tickets oder Tokens.
- **Keine Teilen-Links:** weder MCP noch Tickets erzeugen URLs mit dauerhaftem Zugriffsrecht.
- Cloudflare-Zugangsdaten stehen nie in Tool-Ausgaben, Skripten oder Logs, sondern nur als Umgebungsvariablen des Geräts.

## Owner-Schritte (außerhalb des Repos)

- **O-1 Cloudflare:** In cloudflare-config den Eintrag `transfer` (Subdomain `transfer-cloud`, Origin
  `http://127.0.0.1:8101`) in `infra/sites.auto.tfvars` um `service_token = true` ergänzen (optional
  `service_token_duration`, Standard `8760h`), anwenden. Client-ID und -Secret stehen **nur einmal** im
  Terraform-Output `service_tokens`; sofort sichern.
- **O-2 Macs:** Service-Token im Schlüsselbund bzw. als `TRANSFER_CF_CLIENT_ID` / `TRANSFER_CF_CLIENT_SECRET` in der
  Umgebung ablegen, nicht ins Repo; Ablauf nach einem Jahr vormerken. `transfer-cli` per `go install` (siehe oben)
  oder den curl-Fallback nutzen.
- **O-3 VPS:** In `.env` `TRANSFER_MCP_TOKEN` (`openssl rand -hex 32`) und
  `TRANSFER_PUBLIC_URL=https://transfer-cloud.ddf6.de` setzen, `docker compose up -d`.
- **O-4 Gateway:** Backend `transfer` eintragen (Tabelle oben); die Clients nutzen weiter nur das Gateway. Uploads
  brauchen zusätzlich O-1 und O-2.

## Fehlersuche

| Symptom | Ursache |
| --- | --- |
| `transfer_*` fehlt im Gateway | `TRANSFER_MCP_TOKEN` nicht gesetzt (MCP aus), Token im Gateway ≠ Token in transfer, oder kein gemeinsames Netz. Start-Log von transfer zeigt `MCP aktiv`. |
| `401` vom Backend | falsches internes Token. |
| `403` vom Backend | Host-Header nicht in `TRANSFER_MCP_HOSTS` (z. B. anderer Containername). |
| `prepare_upload`: `TRANSFER_PUBLIC_URL ist nicht gesetzt` | Variable in `.env` ergänzen. |
| CLI Exit `5`, „Cloudflare Access hat die Anfrage abgelehnt“ | Service-Token fehlt/abgelaufen oder die Access-Richtlinie erlaubt ihn nicht (O-1/O-2). |
| CLI Exit `4`, „Ticket ungültig …“ | Ticket abgelaufen, bereits verbraucht oder transfer wurde neu gestartet: `prepare_upload` erneut aufrufen. |
