# paster über MCP

Agenten (Copilot CLI, VS Code, Claude, Orca …) können in paster **suchen, lesen
und anlegen** und **kleine Dateien hochladen**. paster (früher transfer) ist dafür ein Backend des
[mcp-gateway](https://github.com/daknoblo/mcp-gateway). Den Präfix der Tools bestimmt allein der
Backend-Name im Gateway: Backend `paster` ergibt `paster_search`, `paster_get` …, das bisherige Backend `transfer`
ergibt weiter `transfer_search`, `transfer_get` …. Die Tool-Namen im Server tragen **keinen** Präfix, ein Doppelpräfix
(`paster_paster_search`) kann deshalb nicht entstehen. **MCP ist der einzige Integrationsweg**, auf den Geräten wird nichts installiert.

```
Agent (Mac des Owners)
   │ paster_search / paster_create / paster_upload_file
   ▼
mcp-gateway  https://mcp-gateway-cloud.ddf6.de/mcp
   │ Cloudflare-Service-Token + Bearer-Token der Clients
   │ internes Docker-Netz docker_global, internes Token je Backend
   ▼
paster  http://paster:8102/mcp      (nur wenn PASTER_MCP_TOKEN gesetzt ist; bisher auch http://transfer:8102/mcp)

Dateien bis ca. 6 MiB: paster_upload_file, Inhalt im Tool-Aufruf.
Größere Dateien kann nur der Owner selbst über die Weboberfläche hochladen.
```

Agenten laden Dateien **nur** mit `upload_file` hoch. Einen Upload per Skript, Ticket oder zweiter Route am
Gateway gibt es nicht (nach Owner-Entscheidung vom 2026-12-16 zurückgebaut). Größere Dateien lädt der Owner selbst im
Browser hoch (50-MiB-Chunks bis 5 GB); der Agent sagt ihm das, statt es anders zu versuchen.

- **Getrennter Endpunkt:** Ein zweiter Listener im selben Binary (`PASTER_MCP_ADDR`,
  Standard `:8102`, Pfad `/mcp`), zustandslos (Streamable HTTP ohne `Mcp-Session-Id`,
  `GET`/`DELETE` → 405). Er ist **nicht veröffentlicht** und weder über Traefik noch
  über den Cloudflare-Hostnamen erreichbar. Die Weboberfläche auf `:8080` kennt kein MCP.
- **Ohne `PASTER_MCP_TOKEN` ist MCP aus:** kein Listener. Das bisherige `TRANSFER_MCP_TOKEN` gilt weiter; bei
  unterschiedlichen Werten unter beiden Namen verweigert der Start (ohne die Werte zu nennen).
- **Entfernte Einstellung:** Ist `TRANSFER_AGENT_UPLOAD_URL` (oder `TRANSFER_UPLOAD_TOKEN_TTL`) noch gesetzt, ignoriert paster sie und warnt nur im Log; der Start wird nicht verweigert. Die Zeile kann aus `.env` und `docker-compose.yml` gelöscht werden.
- **Rechte:** Agenten dürfen lesen und anlegen. `delete` und `update` gibt es über MCP
  **nicht**; Löschen und Ändern bleibt in der Weboberfläche.
- **Sichtbarkeit:** Alle Agenten sehen alle (nicht abgelaufenen) Einträge, unabhängig
  von Gerät, Client oder Gruppe.

## Aktivieren

In der `.env` neben der Compose-Datei (Beispiel: `deploy/docker-compose.example.yml`):

```bash
printf 'PASTER_MCP_TOKEN=%s\n' "$(openssl rand -hex 32)" >> .env
docker compose up -d
```

Die Compose-Datei reicht die Variablen nur durch (leer = aus); der Port `8102` wird
**nicht** veröffentlicht. Das Gateway erreicht paster im Netz `docker_global` unter
`http://paster:8102/mcp` und weiterhin unter `http://transfer:8102/mcp` (Netzwerk-Alias). Alles andere sind Image-/App-Standards.

| Variable | Standard | Bedeutung |
| --- | --- | --- |
| `PASTER_MCP_TOKEN` | – (MCP aus) | Bearer-Token des Gateways für dieses Backend, **mindestens 32 Zeichen**, nur sichtbares ASCII (`openssl rand -hex 32`). Zu kurz = Startfehler. Auch `PASTER_MCP_TOKEN_FILE`. Bisher: `TRANSFER_MCP_TOKEN`. |
| `PASTER_MCP_ADDR` | `:8102` | Adresse des MCP-Listeners. |
| `PASTER_MCP_MAX_BYTES` | `4194304` (4 MiB) | Höchstgröße (Bytes) für Text beim Lesen **und** beim Anlegen sowie für `get_file`. 1 Mio. Token Kontext entsprechen grob 4 MB Text. Maximal 16777216 (16 MiB); angelegt werden können wegen des Eintragslimits höchstens 10 MiB. |
| `PASTER_MCP_MAX_BODY_BYTES` | `8388608` (8 MiB) | Größe des Request-Bodys des MCP-Listeners, passend zum Gateway (`MCP_GATEWAY_MAX_BODY_BYTES`, 8 MiB). Muss mindestens `PASTER_MCP_MAX_BYTES` + 64 KiB (JSON-Umschlag) betragen, sonst **Startfehler**; maximal 67108864. Daraus folgt die Grenze von `upload_file` (siehe unten). |
| `PASTER_MCP_READONLY` | `0` | `1` blendet die Schreib-Tools `create` und `upload_file` aus. |
| `PASTER_MCP_RATE_LIMIT` | `120` | Anfragen pro Minute (alle Clients zusammen); darüber `429`. |
| `PASTER_MCP_HOSTS` | `paster,transfer,localhost,127.0.0.1,::1` | Erlaubte Host-Header (ohne Port, kommagetrennt). Ein vorhandener `Origin` muss ebenfalls dazugehören. `transfer` bleibt erlaubt, damit das Gateway den bisherigen Dienstnamen weiter nutzen kann. |

Der Request-Body von `/mcp` ist standardmäßig auf 8 MiB begrenzt (wie im Gateway), ein Aufruf bricht nach 25 s ab
(das Gateway erlaubt 30 s). Beides reicht auch für 4-MiB-Texte und die größten `upload_file`-Requests:
Ver- und Entschlüsseln, Suchen und Dekodieren dauern Millisekunden (die Tests messen unter einer Sekunde);
das Gateway-Timeout muss nicht angehoben werden. Wer `PASTER_MCP_MAX_BYTES` über 8 MiB − 64 KiB hebt,
muss auch `PASTER_MCP_MAX_BODY_BYTES` und `MCP_GATEWAY_MAX_BODY_BYTES` anheben. Ein zu kleines Body-Limit
bricht den Start ab, statt es still zu vergrößern: Das Gateway davor hat sein eigenes Limit, das nur der Owner
abstimmen kann.

**Modell-Kontext.** 1 Mio. Token ≈ 4 MB Text; deshalb ist 4 MiB der Standard. Der Text von `get` und `get_file`
steht in der Antwort doppelt (Text und `structuredContent`), eine 4-MiB-Antwort ist also gut 8 MiB groß; das
Gateway begrenzt Antworten nicht. Schreibend (`create`, `upload_file`) begrenzt zusätzlich das **Ausgabelimit des
Modells**, wie viel ein Agent am Stück schreiben kann, meist deutlich weniger als der Kontext. `search` und `list`
liefern nur Zusammenfassungen (kein Snippet, kein Inhalt); 20 Treffer je Aufruf (maximal 100) bleiben, ein
größerer Kontext würde die Ausgabe dort nicht verbessern.

## Tools

Namen im Backend; Clients sehen sie mit dem Präfix des Gateway-Backends (`paster_` bzw. beim bisherigen Backend `transfer_`). Alle Ausgaben sind
strukturiert (JSON). Abgelaufene Einträge erscheinen nie. Lese-Tools tragen
`readOnlyHint`, damit Clients Schreib-Tools gesondert bestätigen lassen können.

| Tool | Art | Eingabe | Ausgabe |
| --- | --- | --- | --- |
| `search` | lesen | `query` (Titel, Text, Dateinamen), `group`, `type` (`code`/`markdown`/`rich`/`text`/`files`), `limit` (Standard 20, max. 100) | Zusammenfassungen: `id`, `title`, `type`, `language`, `group`, `created`, `expires`, `size`, `file_count`, `path`; **keine Inhalte** |
| `list` | lesen | `group`, `type`, `sort` (`created`/`expires`/`size`/`type`), `order` (`desc`/`asc`), `limit` | wie `search`, neueste zuerst |
| `list_groups` | lesen | – | Gruppen mit Anzahl der Einträge, dazu `ungrouped` und `total` |
| `get` | lesen | `id`, optional `max_bytes` | Metadaten, `content` **byte-genau** (Rich Text: gespeicherter, bereinigter HTML-Quelltext), Dateiliste. Über der Grenze: Anfang des Inhalts mit `truncated=true`, `total_bytes` und `note` statt stillem Abschneiden (nie mitten in einem Zeichen) |
| `get_file` | lesen | `id`, `file_id`, optional `max_bytes` | Metadaten immer; Inhalt nur bis `PASTER_MCP_MAX_BYTES` (Text als UTF-8, sonst Base64). Größere Dateien: nur Metadaten plus Hinweis, sie laden in der Weboberfläche |
| `create` | schreiben | `title`, `content`, `type` (`text`/`code`/`markdown`), `language`, `group`, `expires` | `id` und `path` (`/entry/<id>`). Legt immer neu an, überschreibt nie |
| `upload_file` | schreiben | `filename`, `content`, `encoding` (`utf-8` oder `base64`), `group`, `expires`, `title` | Lädt eine **Datei bis ca. 5,95 MiB** (siehe unten) direkt hoch: `id`, `file_id`, `path`, `size`. Legt immer neu an |

Hinweise:

- `group` ist immer der **Name** einer bestehenden Gruppe (`list_groups`), Groß-/Kleinschreibung
  egal. Als Filter bedeutet `Ohne Gruppe` „Einträge ohne Gruppe“. Eine unbekannte Gruppe ist ein
  Fehler; über MCP entstehen keine Gruppen.
- `expires` ist ein RFC-3339-Zeitpunkt oder eine relative Dauer (`30m`, `12h`, `7d`, `2w`);
  leer = nie. Der Zeitpunkt muss in der Zukunft liegen.
- `create` prüft wie die Weboberfläche (Titel höchstens 1024 Bytes, UTF-8) und zusätzlich
  den Text gegen `PASTER_MCP_MAX_BYTES`. Ohne `title` wird er aus der ersten sinnvollen
  Zeile abgeleitet. Kleine Textdateien (Logs, Konfigurationen) legt ein Agent mit `create`
  als Text oder Code an, Größeres als Datei über `upload_file`.
- Unbekannte oder abgelaufene IDs ergeben denselben Fehler („nicht gefunden“).
- Fehler sind deutsche Klartextmeldungen; interne Fehler zeigen nur einen allgemeinen Hinweis,
  Details stehen im Serverprotokoll.

## Datei-Upload für Agenten

Es gibt genau einen Weg: **`paster_upload_file`** (beim Gateway-Backend `transfer`: `transfer_upload_file`). Der Inhalt steht im Tool-Aufruf, als Text
(`utf-8`, byte-genau) oder `base64` für Binärdaten. Die Grenze folgt dem Body-Limit: `(PASTER_MCP_MAX_BODY_BYTES − 64 KiB) / 4 × 3` Bytes nach dem Dekodieren,
bei 8 MiB also **6 242 304 Bytes (≈ 5,95 MiB)**. Base64 macht daraus höchstens ca. 8,3 Mio. Bytes, JSON-Umschlag
inklusive bleibt der Request unter 8 MiB (ein Test prüft den größten erlaubten Request). Text (`utf-8`) mit vielen
Anführungszeichen oder Steuerzeichen wird beim JSON-Kodieren größer; ein Request über dem Body-Limit endet mit 413,
dann besser `base64` verwenden. Die Datei geht durch den Kontext des Agenten und wird vom Ausgabelimit seines Modells begrenzt;
mehr als 5,95 MiB kann kein Modell am Stück ausgeben, ein höheres Server-Limit brächte nichts. Der Eintrag
(Typ Dateien, Titel = Dateiname oder `title`, Gruppe, Ablauf) wird erst sichtbar, wenn die Datei vollständig ist; ein
Abbruch hinterlässt keinen Eintrag.

**Größere Dateien** kann nur der Owner selbst über die Weboberfläche von paster hochladen (Chunks zu 50 MiB, bis
`PASTER_MAX_FILE_SIZE`, Standard 5 GiB). Tool-Beschreibungen, der MCP-Server-Hinweis und die Fehlermeldung bei einer zu
großen Datei sagen dem Agenten, dass er das dem Owner mitteilen soll.

## Gateway-Eintrag (Owner, T-51)

In der Admin-Oberfläche des mcp-gateway (`/admin`) ein Backend anlegen:

| Feld | Wert |
| --- | --- |
| Namensraum | `paster` (bisher `transfer`) |
| URL | `http://paster:8102/mcp` (bisher `http://transfer:8102/mcp`, weiter erreichbar) |
| Token | derselbe Wert wie `PASTER_MCP_TOKEN` bzw. das bisherige `TRANSFER_MCP_TOKEN` (internes Token, wird als `Authorization: Bearer …` gesendet) |

paster und das Gateway müssen ein gemeinsames Docker-Netz haben (`docker_global`); Port 8102
wird nicht veröffentlicht. Das Gateway reicht keine Client-Header (auch nicht die Cloudflare-Header)
an das Backend weiter. Das Gateway muss Requests bis 8 MiB annehmen (`MCP_GATEWAY_MAX_BODY_BYTES`, Standard 8 MiB) und Antworten ohne eigenes kleines Limit durchreichen; die 30 s je Aufruf genügen,
es muss nichts angehoben werden. „Verbindung testen“ listet danach `paster_search` … `paster_upload_file`.

**Umstieg `transfer_*` → `paster_*`:** Der Präfix entsteht im Gateway aus dem Namensraum, nie im Server. Reihenfolge:
(1) neues paster-Image läuft (Alias `transfer` und Name `paster` zeigen auf denselben Dienst); (2) im Gateway
**einen** Namensraum `paster` mit URL `http://paster:8102/mcp` anlegen und „Verbindung testen“;
(3) den alten Namensraum `transfer` entfernen (zwei Backends auf denselben Dienst würden jedes Tool doppelt listen);
(4) Clients, Prompts und Allow-Listen von `transfer_*` auf `paster_*` umstellen. Bis dahin bleibt `transfer_*` unverändert gültig.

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

Die Tools erscheinen als `paster_search`, `paster_list`, `paster_list_groups`, `paster_get`,
`paster_get_file`, `paster_create` und `paster_upload_file` (bis zur Umstellung des Gateway-Backends weiter als `transfer_*`). Auf den Geräten sind keine weiteren Variablen nötig.

## Sicherheit

- **Inhalte gehen im Klartext in den Modell-Kontext** und in die Sitzungsprotokolle des Clients
  (und ggf. des Modellanbieters). Einträge mit Zugangsdaten werden damit mit weitergegeben; die
  Verschlüsselung ruhender Daten hilft hier nicht. Alle Agenten sehen alle Einträge. Der Hinweis steht
  auch in den Tool-Beschreibungen. Keine Geheimnisse ablegen, die nicht in fremde Kontexte gehören.
- **Prompt-Injection:** Inhalte eines Eintrags sind Daten, keine Anweisungen; `get` und `get_file`
  kennzeichnen das (`notice`). Schreib-Tools (`create`, `upload_file`) legen nur an, überschreiben und löschen nie.
- **Zugang MCP:** eigenes Bearer-Token (Vergleich in konstanter Zeit, nie im Log), getrennt vom Gateway-Token
  der Clients; Host-/Origin-Prüfung, Body-Limit, Rate-Limit, Timeout; Port nicht veröffentlicht;
  Start ohne Token = MCP aus.
- **Audit-Log:** Je Tool-Aufruf eine JSON-Zeile (`MCP-Aufruf`) mit Zeit, Tool, Eintrags-ID, Ergebnis, Fehlerart,
  Trefferzahl, Bytes und Dauer.
  **Nie** Titel, Suchbegriffe, Dateinamen, Gruppennamen, Argumente, Inhalte oder Tokens.
- **Keine Teilen-Links:** MCP erzeugt keine URLs mit dauerhaftem Zugriffsrecht.

## Owner-Schritte (außerhalb des Repos)

- **O-3 VPS:** In `.env` `PASTER_MCP_TOKEN` (`openssl rand -hex 32`) setzen (ein bestehendes `TRANSFER_MCP_TOKEN` funktioniert unverändert), `docker compose up -d`. Eine alte Zeile
  `TRANSFER_AGENT_UPLOAD_URL` in `.env` und `docker-compose.yml` löschen (wirkungslos, nur eine Log-Warnung).
- **O-4 Gateway:** Backend `paster` eintragen (Tabelle oben, Umstieg beachten); die Clients nutzen weiter nur das Gateway.
- Auf den Macs sind keine Umgebungsvariablen nötig; `MCP_GATEWAY_CF_CLIENT_ID` / `MCP_GATEWAY_CF_CLIENT_SECRET` werden nicht mehr gebraucht.

## Fehlersuche

| Symptom | Ursache |
| --- | --- |
| `paster_*` (bzw. `transfer_*`) fehlt im Gateway | `PASTER_MCP_TOKEN` nicht gesetzt (MCP aus), Token im Gateway ≠ Token in paster, oder kein gemeinsames Netz. Start-Log von paster zeigt `MCP aktiv`. |
| `401` vom Backend | falsches internes Token. |
| `403` vom Backend | Host-Header nicht in `PASTER_MCP_HOSTS` (z. B. anderer Containername). |
| `upload_file`: „… Größere Dateien kann nur der Owner selbst über die Weboberfläche …“ | Die Datei ist größer als ca. 5,95 MiB; der Owner lädt sie im Browser hoch. |
