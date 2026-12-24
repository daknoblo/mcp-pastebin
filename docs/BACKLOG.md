# Backlog – mcp-pastebin (früher transfer, dann paster)

> Das Projekt heißt jetzt **mcp-pastebin** (Epic „Umbenennung transfer → paster → mcp-pastebin“, T-107 ff.). Erledigte Einträge,
> Entscheidungen und Verweise unten behalten den damaligen Namen **transfer** als Geschichte; dort wurde nichts umgeschrieben.
> Gültig sind `MCP_PASTEBIN_*`, Image `ghcr.io/daknoblo/mcp-pastebin` (`:latest` aus `main`, `:dev` aus `develop`), Gateway-Backend `mcp-pastebin`; die bisherigen
> `PASTER_*`- und `TRANSFER_*`-Variablen, die Dienstnamen `paster` und `transfer` sowie die Präfixe `paster_*` und `transfer_*` bleiben bis auf Weiteres kompatibel.

Stand: 2026-12-18 · Übersicht: relatives, fettes Erstelldatum (T-106) · Übersicht: Erstelldatum über der Größe, kein „Löschen“ je Zeile (T-105) · „Für Teams kopieren“ (T-104) · „Als Bild kopieren“ in Teilbilder unter 10.000 px (T-103) · Foundry-Deployments in der ganzen Ressourcengruppe (T-100) · Foundry-Deployments wie in ai-ui erkannt, GPT-6/5.5/5.6 über Responses (T-99) · Agenten laden Dateien nur noch mit `upload_file` hoch; der frühere Skript-Upload ist zurückgebaut (T-98) · Status: MVP und Betriebsgrundlage fertig, Epic „Organisation & Komfort“ umgesetzt (PR #13), Epic „transfer über MCP“ umgesetzt (PR #15; offen: Owner-Schritte O-3, O-4), Nachbesserung „Gruppen-„+“ und KI über Foundry“ in PR #16, Nachbesserung „Formular-Zeile, Sprache, Seitenbreite“ in PR #18, zwei kleine Rückfragen offen „Gruppen-„+“ und KI über Foundry“ in PR #16, Nachbesserung „Formular-Zeile, Sprache, Seitenbreite“ in PR #18, zwei kleine Rückfragen offen

## Ziel

Ein **privates, verschlüsseltes Pastebin mit Dateiaustausch** für **einen** Nutzer:
Code, Markdown, Rich Text, reiner Text und Dateien (bis 5 GiB je Datei) ablegen,
wiederfinden, kopieren und herunterladen – von jedem Gerät, ohne Dienst Dritter.
Kein Teilen mit anderen, kein Konto.

Auslieferung als **Docker-Image** (ghcr.io), gehostet auf dem eigenen VPS hinter
Cloudflare (Access) und Traefik.

## Ausgangslage

- Go-Einzelbinary (CGO-frei), SQLite (`modernc.org/sqlite`), eingebettete deutsche
  Oberfläche, CodeMirror 6; Dateien als verschlüsselte Chunks unter `./appdata`.
  Aufbau: [docs/architecture.md](architecture.md), HTTP-API: [docs/api.md](api.md),
  Konfiguration: [docs/configuration.md](configuration.md).
- Betrieb auf dem VPS: `127.0.0.1:8101` → Container `:8080`, externes Docker-Netz
  `docker_global`, Daten in `./appdata`, **Passphrase per Umgebungsvariable**
  (`MCP_PASTEBIN_PASSPHRASE` aus `.env`; bisher `PASTER_PASSPHRASE` bzw. `TRANSFER_PASSPHRASE`, weiter gültig).
- Cloudflare Access schützt den gesamten Hostnamen; die App selbst hat **keinen Login**.
- Repo `daknoblo/mcp-pastebin` (früher `daknoblo/transfer`, dann `daknoblo/paster`; GitHub leitet alte URLs weiter) ist **öffentlich**, `main` per Ruleset geschützt (nur über PR).
  CI (Go, Browser-Tests, Container-Smokes), CodeQL, Dependabot und Release nach ghcr.io
  (`main`, `develop`, Versionstags) laufen; alle Images gehen nach `ghcr.io/daknoblo/mcp-pastebin`
  (`main` → `:latest`, `develop` → ausschließlich `:dev`). Die früheren Pakete `ghcr.io/daknoblo/transfer` und `ghcr.io/daknoblo/paster` werden nicht mehr aktualisiert, ihre Images bleiben für den Rückweg erhalten.
- GitHub-Releases ab 1.0.0 (T-122). Gruppen, KI-Titel und die MCP-Schnittstelle (`docs/mcp.md`) sind umgesetzt.

## Entscheidungen

| # | Thema | Entscheidung |
|---|---|---|
| E1 | Zugang | Kein Login in der App. Cloudflare Access schützt den ganzen Hostnamen, der Origin ist nicht direkt erreichbar. Wer die App erreicht, kann alles lesen und löschen. |
| E2 | Teilen | **Keine Teilen-Links**, keine öffentlichen Freigaben, kein Mehrbenutzerbetrieb. Bewusste Grenze, kein offener Punkt. |
| E3 | Verschlüsselung ruhender Daten | Passphrase aus der Umgebung → Argon2id (64 MiB, 3 Durchläufe, 4 Lanes, Salt in `vault.json`) → AES-256-GCM. Gilt für Inhalt, Titel, Dateinamen und Dateien (Stream-Format `TRS1`, 1-MiB-Frames). Falsche oder fehlende Passphrase = **kein Start**. Passphrase verloren = Daten verloren. Keine Ende-zu-Ende-Verschlüsselung: Der Server hält den Schlüssel im Speicher. |
| E4 | Markdown und Suche | **Serverseitig**: GFM-Rendering mit Hervorhebung und Sanitizing; Suche über Titel, Text und Dateinamen im entschlüsselten Speicher des Prozesses. Quelltext bleibt byte-genau (Tabs, CRLF, BOM). |
| E5 | Ablaufdatum | Standard **nie**. Optional je Eintrag, absolut (UTC), beim Lesen erzwungen und per Hintergrundjob gelöscht. |
| E6 | Uploads | Fortsetzbar in **50-MiB-Chunks** (unter dem 100-MB-Limit von Cloudflare), bis 5 GiB je Datei, höchstens 100 Dateien je Eintrag. Kein Multipart, kein Klartext auf der Platte. Downloads immer als Anhang. |
| E7 | Betrieb | Compose minimal nach Owner-Vorlage (`127.0.0.1:8101:8080`, `./appdata`, `docker_global`, nur die Passphrase). Das Image bereitet das Datenverzeichnis per `container-init` selbst vor – **kein manuelles `chown`**. |
| E8 | Sprache | Oberfläche ausschließlich Deutsch. |
| E9 | Lizenz | MIT. |
| E10 | Technik | Go 1.27.x, `net/http`, `html/template` und schlichtes CSS statt templ/Tailwind; einziger JS-Build ist das eingecheckte CodeMirror-/DOMPurify-Bündel; alles lokal, kein CDN. Distroless, Nicht-root (UID/GID 65532), amd64 und arm64. |
| E11 | MCP: Rolle | Owner 2026-12-15: transfer ist ein Backend des **mcp-gateway** mit Namensraum `transfer_…` (Tools `transfer_search` …); nur im Docker-Netz `docker_global` erreichbar. |
| E12 | MCP: Endpunkt | Im **selben Binary**, **zweiter, nicht veröffentlichter Listener** (`:8102`, Pfad `/mcp`), getrennt von der Web-Oberfläche. Zustandslos, Go-SDK v1.9.x, eigenes Bearer-Token `TRANSFER_MCP_TOKEN`; ohne Token ist MCP aus. |
| E13 | MCP: Rechte | Agenten dürfen **lesen und schreiben**: `create` für Text/Code/Markdown mit Gruppe und Ablauf, dazu Datei-Upload (E15). `delete` und `update` gibt es über MCP **nicht**; Löschen bleibt in der Web-Oberfläche (siehe „Später“). |
| E14 | MCP: Texte | Lesen und Anlegen von Text nur bis 4 MiB (`TRANSFER_MCP_MAX_BYTES`, ursprünglich 256 KiB; 1 Mio. Token Kontext ≈ 4 MB), weil Inhalte im Klartext in den Modell-Kontext gehen; das Gateway erlaubt 8 MiB je Request und 30 s je Aufruf (T-96). Größeres läuft als Datei. |
| E15 | Datei-Upload für Agenten | Nur über MCP und nur mit `transfer_upload_file`, nichts zu installieren (E19). Die Datei steht als Text oder Base64 im Aufruf; Grenze ca. 5,95 MiB, abgeleitet aus dem Body-Limit von 8 MiB (T-96). Größere Dateien lädt der Owner selbst in der Weboberfläche hoch (bis 5 GiB, E6); der Agent weist ihn darauf hin. Es gibt kein Skript, kein Ticket und keine zweite Route (T-98). |
| E16 | MCP: Sichtbarkeit | Alle Agenten sehen alle Einträge, keine Trennung nach Gerät, Client oder Gruppe (wie beim Gateway und mcp-vault). |
| E17 | Zugang Agenten-Upload | Ersetzt durch T-98 (Owner 2026-12-16): Es gibt keinen Agenten-Upload über Gateway oder Skript. Der transfer-Hostname bekommt kein Service-Token (cloudflare-config bleibt unverändert); der MCP-Listener `:8102` bietet nur `/mcp`. |
| E18 | Reihenfolge | Das MCP-Epic beginnt **nach dem Gruppen-PR** (T-10), damit `group` von Anfang an funktioniert. |
| E19 | Kein `transfer-cli` | Owner 2026-12-15: transfer wird **nur über MCP** angebunden; kein `transfer-cli` und kein anderes zu installierendes Werkzeug. Agenten laden nur mit `upload_file` hoch (E15, E17). |

## Sicherheit

- Cloudflare Access vor dem Hostnamen; Origin nur über `127.0.0.1` bzw. `docker_global` erreichbar, nie ungeschützt veröffentlichen.
- Strikte CSP (Skripte nur extern und same-origin), Same-Origin-Schutz und `X-Transfer-Request` für alle ändernden Requests, zufällige 128-Bit-IDs, keine Pfade aus Nutzereingaben.
- Logs ohne Inhalte, Suchbegriffe, Titel, Dateinamen und Passphrase. `CF-Connecting-IP` nur fürs Log.
- Das Krypto-Format ist getestet, aber **nicht unabhängig geprüft** (siehe T-81).
- Für MCP gelten zusätzliche Regeln, siehe Epic „transfer über MCP“. Der transfer-Hostname bekommt kein Service-Token (E17).

## Backlog

### Erledigt

- [x] **T-00** Repo `daknoblo/transfer` angelegt (öffentlich), Ruleset `protect-default-branch` auf `main`, Dependabot (gomod, npm, docker, github-actions).
- [x] **T-01** MVP: verschlüsselte Text-/Dateiablage mit Code, Markdown, Rich Text, Text und Dateien; Suche, Sortierung, Einzel-/Mehrfachlöschen, Ablaufdatum; CI, CodeQL, Release nach ghcr.io. [#1](https://github.com/daknoblo/transfer/pull/1)
- [x] **T-02** Minimale Compose-Datei mit sicheren Image-/App-Defaults (`TZ`, `TMPDIR`, eingebettete Zeitzonen). [#6](https://github.com/daknoblo/transfer/pull/6)
- [x] **T-03** Compose nach Owner-Vorlage (`127.0.0.1:8101`, `./appdata`, `docker_global`) und `container-init` statt manuellem `chown`; Shutdown in 5 s. [#7](https://github.com/daknoblo/transfer/pull/7)
- [x] **T-04** Repo-Standard: MIT-`LICENSE`, `SECURITY.md`, `.npmrc` mit öffentlicher Registry (behebt Dependabot-Fehler bei npm). [#10](https://github.com/daknoblo/transfer/pull/10)
- [x] **T-05** Dependabot-Updates: `actions/upload-artifact` 7 [#2](https://github.com/daknoblo/transfer/pull/2), `docker/login-action` 4.8.0 [#3](https://github.com/daknoblo/transfer/pull/3), `golang.org/x/net` 0.63.0 [#4](https://github.com/daknoblo/transfer/pull/4), `github/codeql-action` 4.39.5 [#5](https://github.com/daknoblo/transfer/pull/5), `actions/setup-node` 7 [#8](https://github.com/daknoblo/transfer/pull/8), `golang.org/x/crypto` 0.60.0 [#9](https://github.com/daknoblo/transfer/pull/9).
- [x] **T-06** Go 1.27.5 und `golang.org/x/net` 0.64.0 (GO-2026-7052). [#11](https://github.com/daknoblo/transfer/pull/11)
- [x] **T-07** Dieses Backlog angelegt, inkl. Vorschlag für das MCP-Epic. [#12](https://github.com/daknoblo/transfer/pull/12)

### Epic „Organisation & Komfort“ (fertig, [#13](https://github.com/daknoblo/transfer/pull/13))

- [x] **T-10** Gruppen: in den Einstellungen anlegen, umbenennen, löschen; Tabs zwischen Suche und Liste zum Filtern; Gruppe je Eintrag wählbar. [#13](https://github.com/daknoblo/transfer/pull/13)
- [x] **T-11** KI: Endpunkt in den Einstellungen (wie waim/enhancer/forecast-tool) und KI-generierter Titel beim Einfügen. [#13](https://github.com/daknoblo/transfer/pull/13)
- [x] **T-12** Formular-Layout: Sprache/Format unter dem Titel, „Textdatei einlesen“ neben dem Titel. [#13](https://github.com/daknoblo/transfer/pull/13)
- [x] **T-13** Version im Footer. [#13](https://github.com/daknoblo/transfer/pull/13)

### Epic „transfer über MCP“ (umgesetzt in [#15](https://github.com/daknoblo/transfer/pull/15); Owner-Schritte offen)

Agenten (Copilot CLI, VS Code, Claude, Orca …) sollen Einträge **suchen, lesen und
anlegen** und **Dateien hochladen** können. transfer wird dafür ein **Backend des
mcp-gateway** mit Namensraum `transfer_…`, nach demselben Muster wie `vault_…`.
Die Entscheidungen E11–E18 stehen oben; hier steht, wie sie umgesetzt werden.

```
Agent (Mac des Owners)
   │ transfer_search / transfer_get / transfer_create / transfer_upload_file
   ▼
mcp-gateway  https://mcp-gateway-cloud.ddf6.de/mcp
   │ Cloudflare Service-Token + Bearer-Token der Clients
   │ internes Docker-Netz docker_global, internes Token je Backend
   ▼
transfer  http://transfer:8102/mcp      (nur wenn TRANSFER_MCP_TOKEN gesetzt ist)
```

Dateien bis ca. 5,95 MiB gehen mit `transfer_upload_file` durch MCP; größere lädt der Owner in der Weboberfläche hoch.

#### Einbettung in die MCP-Architektur

Nach [mcp-gateway](https://github.com/daknoblo/mcp-gateway) (Backlog, README auf `develop`):

- Das Gateway ist der **einzige externe MCP-Endpunkt** (Cloudflare Access mit Service-Token plus Bearer-Token, Host-/Origin-Prüfung). Backends hängen nur im internen Docker-Netz und tragen ein **eigenes internes Token** (`Authorization: Bearer …`). Header der Clients werden nie weitergereicht.
- Namensräume: Tool `search` im Backend `transfer` heißt für Clients `transfer_search`. Backends werden in der Admin-Oberfläche des Gateways (`/admin`) eingetragen, ohne Neustart.
- Das Gateway begrenzt Requests auf **8 MiB** (`MCP_GATEWAY_MAX_BODY_BYTES`, ursprünglich 1 MiB), Backend-Aufrufe auf **30 s** und 600 Anfragen/min. Dateien über ca. 5,95 MiB laufen deshalb **nicht** durch MCP (E14, E15).
- transfer ist schon im Netz `docker_global`; das Gateway erreicht es dort ohne neue Veröffentlichung.

#### Technik

| Thema | Festlegung |
|---|---|
| SDK | Offizielles **Go-SDK** `github.com/modelcontextprotocol/go-sdk`, Stand 2026-12-15 **v1.9.1** (2026-12-07). Spezifikation **2026-07-28** plus 2025-11-25, 2025-06-18, 2025-03-26, 2024-11-05; zustandslose Option vorhanden. Gepinnt, Updates per Dependabot. |
| Transport | **Streamable HTTP**, zustandslos (`StreamableHTTPOptions{Stateless: true}`), kein `Mcp-Session-Id`, GET/DELETE → 405. |
| Ort | Im **bestehenden Binary** (der Store ist durch Dateisperre und den Schlüssel im Prozess exklusiv; ein zweiter Container könnte die Daten nicht öffnen). |
| Listener | **Zweiter Listener** `TRANSFER_MCP_ADDR` (Standard `:8102`), im Compose **nicht veröffentlicht**; Pfad `/mcp`. Weder über Traefik noch über den Cloudflare-Hostnamen erreichbar. |
| Schalter | `TRANSFER_MCP_TOKEN` (oder `_FILE`), ≥ 32 Byte, konstante Zeit. **Ohne Token ist MCP aus** (kein Listener). Zu kurzes Token = Startfehler. `TRANSFER_MCP_READONLY=1` schaltet die Schreib-Tools ab (Standard: an). |
| Limits | `TRANSFER_MCP_MAX_BYTES` (Standard 4 MiB) für Texte beim Lesen **und** beim Anlegen; `TRANSFER_MCP_MAX_BODY_BYTES` (Standard 8 MiB); Rate-Limit (Standard 120/min); Aufruf-Timeout unter den 30 s des Gateways. |
| Host/Origin | Erlaubte Hosts konfigurierbar (Standard `transfer`, `localhost`, `127.0.0.1`). |
| Compose | Eine Zeile mehr in `environment` (`TRANSFER_MCP_TOKEN`); Port 8102 bleibt unveröffentlicht. Eine alte Zeile `TRANSFER_AGENT_UPLOAD_URL` wird ignoriert (Warnung im Log). |

#### Tools

Namen im Backend; Clients sehen sie mit Präfix `transfer_`. Alle Ausgaben sind
strukturiert (JSON) und enthalten **nur nicht abgelaufene Einträge**. Annotationen
setzen (`readOnlyHint` bei Lese-Tools), damit Clients Schreib-Tools gesondert
bestätigen lassen können.

| Tool | Art | Eingabe | Ausgabe |
|---|---|---|---|
| `search` | lesen | `query` (Titel, Text, Dateinamen), `group`, `type` (`code`/`markdown`/`rich`/`text`/`files`), `limit` (Standard 20, max. 100) | Zusammenfassungen: `id`, `title`, `type`, `language`, `group`, `created`, `expires`, `size`, Dateianzahl. **Keine Inhalte** im Treffer. |
| `list` | lesen | `group`, `type`, `sort`, `limit` | wie `search`, neueste zuerst |
| `list_groups` | lesen | – | Gruppen mit Anzahl der Einträge (nach T-10) |
| `get` | lesen | `id`, optional `max_bytes` | Metadaten, `content` **byte-genau** als Text (Rich Text: gespeicherter, sanitisierter HTML-Quelltext), Dateiliste. Über dem Limit: `truncated=true`, `total_bytes` und Fehlerhinweis statt stillem Abschneiden. |
| `create` | schreiben | `title`, `content`, `type` (`text`/`code`/`markdown`), `language`, `group`, `expires` | `id` und Pfad `/entry/<id>`. Legt immer neu an, überschreibt nie. `group` nur als Name einer **bestehenden** Gruppe (unbekannt = Fehler). `expires` als RFC-3339-Zeitpunkt oder relative Dauer (`7d`); Standard **nie**. |
| `upload_file` | schreiben | `filename`, `content`, `encoding` (`utf-8` oder `base64`), `group`, `expires`, `title` | Lädt eine Datei bis ca. 5,95 MiB direkt hoch: `id`, `file_id`, `path`, `size`. Größere Dateien lädt nur der Owner in der Weboberfläche hoch. |
| `get_file` | lesen | `id`, `file_id`, optional `max_bytes` | Metadaten immer. Inhalt nur bis `TRANSFER_MCP_MAX_BYTES`: Text als UTF-8, sonst Base64. Größere Dateien: nur Metadaten plus Hinweis, sie in der Weboberfläche zu laden. |

`delete` und `update` gibt es über MCP **nicht** (E13); Löschen bleibt in der
Web-Oberfläche. Kleine Textdateien (Logs, Konfigurationen) legt ein Agent einfach
mit `create` als Text/Code an.

#### Datei-Upload für Agenten

Agenten laden Dateien **nur mit `transfer_upload_file`** hoch (E15): Inhalt als Text oder Base64 im Aufruf,
bis ca. 5,95 MiB (abgeleitet aus dem Body-Limit von 8 MiB, T-96), mit denselben Prüfungen wie `create`
(Dateiname, Gruppe, Ablauf). Größere Dateien (bis 5 GiB, E6) lädt der Owner selbst in der Weboberfläche hoch;
der Agent weist ihn darauf hin. Dateiinhalte laufen damit durch den Modell-Kontext, deshalb die Grenze.
Ein Download größerer Dateien über MCP ist nicht vorgesehen: `get_file` liefert nur bis `TRANSFER_MCP_MAX_BYTES`.

> **Historie:** Ein früherer Weg mit Einmal-Ticket und curl-Skript über das mcp-gateway wurde mit [#20](https://github.com/daknoblo/transfer/pull/20) gebaut und mit [#21](https://github.com/daknoblo/transfer/pull/21) auf Owner-Entscheidung vom 2026-12-16 wieder entfernt (T-97, T-98). Er gilt nicht mehr.

#### Sicherheit (MCP)

- **Inhalte gehen im Klartext in den Modell-Kontext** und in die Sitzungsprotokolle des Clients (und ggf. des Modellanbieters). Einträge, die Zugangsdaten enthalten, werden damit mit weitergegeben; die Verschlüsselung ruhender Daten (E3) hilft hier nicht. Alle Agenten sehen alle Einträge (E16). Hinweis gehört in die Doku (T-53) und in die Tool-Beschreibung.
- **Prompt-Injection:** Inhalte eines Eintrags sind Daten, keine Anweisungen; Ausgabe als Daten kennzeichnen. Schreib-Tools nur anlegend, nie überschreibend oder löschend.
- **Audit-Log:** Zeit, Tool, Eintrags-ID, Ergebnis, Dauer, Bytes – **nie** Titel, Suchbegriffe, Dateinamen, Argumente, Inhalte oder Tokens.
- **Limits:** Größe je Antwort/Eingabe, Request-Body, Rate-Limit, Timeout.
- **Zugang MCP:** eigenes Bearer-Token (konstante Zeit, ≥ 32 Byte, nie loggen), getrennt vom Gateway-Token der Clients; Port nicht veröffentlicht; Start ohne Token = MCP aus.
- **Keine Teilen-Links:** MCP erzeugt keine URLs mit dauerhaftem Zugriffsrecht (E2).

#### Aufteilung

Ein Worker kann jeden Eintrag direkt umsetzen. **Voraussetzung für alle:** T-10 (Gruppen)
und der Einstellungs-Speicher aus T-10/T-11 sind gemergt. Reihenfolge: Epic 1 → 2 → 3 → 4;
Epic 3 kann nach T-21 parallel zu Epic 2 laufen.

**Epic 1 – MCP-Grundlage und Lesen (MVP)**

- [x] **T-20** Konfiguration in `internal/config`: `TRANSFER_MCP_TOKEN` (`_FILE`), `TRANSFER_MCP_ADDR` (Standard `:8102`), `TRANSFER_MCP_MAX_BYTES` (262144), `TRANSFER_MCP_READONLY`, `TRANSFER_PUBLIC_URL` (später durch `TRANSFER_AGENT_UPLOAD_URL` ersetzt, T-97); Validierung mit klaren Startfehlern (Token < 32 Byte, ungültige URL); ohne Token kein Listener. Dokumentation in `docs/configuration.md`. [#15](https://github.com/daknoblo/transfer/pull/15)
- [x] **T-21** MCP-Server im Binary (`internal/mcp`): go-sdk v1.9.x gepinnt, Streamable HTTP zustandslos, zweiter Listener, Pfad `/mcp`, Bearer-Prüfung in konstanter Zeit, Host-/Origin-Prüfung, Body- und Rate-Limit, Timeouts; sauberes Herunterfahren zusammen mit dem Haupt-Listener. [#15](https://github.com/daknoblo/transfer/pull/15)
- [x] **T-22** Lese-Tools `search`, `list`, `list_groups`, `get` (byte-genau, `truncated`), Annotationen `readOnlyHint`, deutsche Tool-Beschreibungen mit Klartext-Hinweis. [#15](https://github.com/daknoblo/transfer/pull/15)
- [x] **T-23** Audit-Log ohne Inhalte (siehe Sicherheit), JSON-Log wie das übrige Logging. [#15](https://github.com/daknoblo/transfer/pull/15)
- [x] **T-24** Tests: Auth (fehlend/falsch/richtig), Limits, Rate-Limit, Byte-Treue (Tabs, CRLF, BOM), abgelaufene Einträge → nicht auffindbar, nichts davon im Log; Integrationstest mit go-sdk-Client gegen den Listener. [#15](https://github.com/daknoblo/transfer/pull/15)

**Epic 2 – MCP Schreiben (MVP)**

- [x] **T-30** Tool `create` (`title`, `content`, `type` `text`/`code`/`markdown`, `language`, `group`, `expires`): gleiche Prüfungen wie die Web-API (Titel 1024 Byte, Text höchstens `TRANSFER_MCP_MAX_BYTES`, Sanitizing, Gruppe muss existieren, `expires` RFC 3339 oder relativ, Standard nie); mit `TRANSFER_MCP_READONLY=1` nicht registriert. [#15](https://github.com/daknoblo/transfer/pull/15)
- [x] **T-31** Tests: unbekannte Gruppe, ungültiger Ablauf, zu großer Inhalt, Round-Trip `create` → `get` byte-genau, `READONLY` blendet das Tool aus, Audit-Eintrag ohne Titel. [#15](https://github.com/daknoblo/transfer/pull/15)

**Epic 3 – Datei-Upload für Agenten (MVP)**

- [x] **T-40** Einstellung „Maximale Dateigröße für Agenten-Uploads“ in der Web-Oberfläche (Standard 100 MiB, Obergrenze `TRANSFER_MAX_FILE_SIZE`, Anzeige in MB/MiB), im Einstellungs-Speicher; Lesezugriff für den MCP-Teil. [#15](https://github.com/daknoblo/transfer/pull/15) **Zurückgebaut nach Owner-Entscheidung 2026-12-16 (T-98).**
- [x] **T-41** Upload-Tickets im Server (`internal/web` oder `internal/agent`): Erzeugen, Hash im Speicher, TTL (`TRANSFER_UPLOAD_TOKEN_TTL`, Standard 30 min), einmalig, Bindung an Name/Größe/Gruppe/Ablauf, Drosselung bei Fehlversuchen; Endpunkte `init`/`status`/`chunk`/`complete` unter `/api/agent/uploads/…` auf Basis von `AddFile`/`Upload`/`Complete`. [#15](https://github.com/daknoblo/transfer/pull/15) **Zurückgebaut nach Owner-Entscheidung 2026-12-16 (T-98).**
- [x] **T-42** Tool `prepare_upload`: prüft Dateiname (ohne Pfad, ≤ 1024 Byte), Größe gegen T-40 und Gruppe; liefert Ticket, Ablaufzeit und curl-Skript; Fehler mit klaren deutschen Meldungen (Limit, Gruppe unbekannt, `TRANSFER_PUBLIC_URL` fehlt, später „Upload über das Gateway nicht eingerichtet“, T-97). [#15](https://github.com/daknoblo/transfer/pull/15) **Zurückgebaut nach Owner-Entscheidung 2026-12-16 (T-98).**
- [~] **T-43** ~~`cmd/transfer-cli`~~ **gestrichen** (Entscheidung des Owners, E19: nur MCP, nichts installieren). Ersatz: `transfer_upload_file` (Dateien bis ca. 5,95 MiB direkt); größere lädt der Owner im Browser hoch (T-98).
- [x] **T-44** curl-Skript in `prepare_upload` (nur `sh`, `curl`, `dd`; setzt nach Abbruch fort; Cloudflare-Header nur als Variablen); E2E-Test gegen Testserver und Container. [#15](https://github.com/daknoblo/transfer/pull/15) **Zurückgebaut nach Owner-Entscheidung 2026-12-16 (T-98).**
- [x] **T-45** Aufräumen: Agenten-Uploads, deren Ticket abgelaufen ist, ohne `complete` werden samt Eintrag gelöscht; Audit ohne Dateinamen. [#15](https://github.com/daknoblo/transfer/pull/15) **Zurückgebaut nach Owner-Entscheidung 2026-12-16 (T-98).**
- [x] **T-46** Tests: Limit überschritten, unbekannte Gruppe, Ticket falsch/abgelaufen/wiederverwendet, Größe weicht ab, Wiederaufnahme nach Abbruch, 100 MiB in zwei Chunks, Ticket nie im Log, curl-Skript gegen Testserver. [#15](https://github.com/daknoblo/transfer/pull/15) **Zurückgebaut nach Owner-Entscheidung 2026-12-16 (T-98).**
- [~] **T-47** ~~Download größerer Dateien über `prepare_download`~~ **entfällt** (T-98, nie umgesetzt).
- [~] **T-48** ~~`transfer-cli` als Release-Asset~~ **gestrichen** (Entscheidung des Owners, E19).

**Epic 4 – Gateway, Doku, Client**

- [x] **T-50** Compose-Beispiel: `TRANSFER_MCP_TOKEN` und `TRANSFER_PUBLIC_URL` (später `TRANSFER_AGENT_UPLOAD_URL`, T-97) in `environment`, Port 8102 bewusst nicht veröffentlicht; `.env`-Hinweis. [#15](https://github.com/daknoblo/transfer/pull/15)
- [x] **T-51** *(Owner, Anleitung in `docs/mcp.md`)* Backend im Gateway eintragen (Admin-Oberfläche): Namensraum `mcp-pastebin` (bisher `transfer`), URL `http://mcp-pastebin:8102/mcp` (bisher `http://transfer:8102/mcp`, weiter erreichbar), internes Token = `MCP_PASTEBIN_MCP_TOKEN` (bisher `TRANSFER_MCP_TOKEN`).
- [x] **T-52** Gateway-Limits prüfen: Body 1 MiB und 30 s genügen für alle Tools (keine Dateiinhalte); nichts anheben. [#15](https://github.com/daknoblo/transfer/pull/15)
- [x] **T-53** `docs/mcp.md` und README-Abschnitt (Deutsch): Tools, Konfiguration, Sicherheitsmodell inkl. Klartext im Modell-Kontext und Reichweite des Service-Tokens, Client-Beispiel für `~/.copilot/mcp-config.json` (Gateway mit den drei Headern, Tools heißen `transfer_…`), Umgebung für `transfer-cli`, Upload-Ablauf. [#15](https://github.com/daknoblo/transfer/pull/15)
- [x] **T-54** Ende-zu-Ende-Test: Agent-Fluss (suchen, lesen, anlegen, `upload_file`, `prepare_upload` → curl-Skript → Eintrag in Gruppe) in Go-Tests und im Container-Smoke. [#15](https://github.com/daknoblo/transfer/pull/15) **Zurückgebaut nach Owner-Entscheidung 2026-12-16 (T-98).**
- [x] **T-55** Tool `upload_file`: kleine Dateien (≤ 512 KiB, Text oder Base64) direkt über MCP, gleiche Prüfungen wie `create`; Tests, Audit ohne Dateinamen und Inhalt. [#15](https://github.com/daknoblo/transfer/pull/15)

#### Owner-Schritte (außerhalb des Repos)

- [~] **O-1** ~~Cloudflare-Service-Token für den transfer-Hostnamen~~ **entfällt** (E17: cloudflare-config bleibt unverändert).
- [x] **O-2** ~~`MCP_GATEWAY_CF_CLIENT_ID` / `_SECRET` auf den Macs~~ entfällt mit T-98.
- [ ] **O-3** Auf dem VPS in `.env`: `MCP_PASTEBIN_MCP_TOKEN` (`openssl rand -hex 32`; ein vorhandenes `TRANSFER_MCP_TOKEN` gilt weiter). Eine alte Zeile `TRANSFER_AGENT_UPLOAD_URL=…` in `.env` und `docker-compose.yml` löschen (T-98).
- [ ] **O-4** Backend im Gateway eintragen (T-51) und die Clients wie gehabt über das Gateway verwenden. Eine „Upload-Weiterleitung (URL)“ gibt es nicht mehr (T-98).

#### Offene Fragen an den Owner (mit Empfehlung)

Die sechs ursprünglichen MCP-Fragen sind beantwortet (E11–E18). Neu aus der Ausarbeitung:

1. ~~Service-Token auf den ganzen Hostnamen oder enger?~~ **Entschieden (E17):** weder noch; der transfer-Hostname bekommt kein Service-Token, einen Agenten-Upload über das Gateway gibt es nicht mehr (T-98).
2. ~~Wie kommt `transfer-cli` auf die Macs?~~ **Entschieden (E19):** gar nicht; transfer wird nur über MCP angebunden, Agenten laden mit `upload_file` hoch (E15).

### Nachbesserung „Gruppen-„+“ und KI über Foundry“ ([#16](https://github.com/daknoblo/transfer/pull/16))

- [x] **T-60** Gruppe direkt in der Tab-Leiste anlegen: „+“-Tab (aria-label „Neue Gruppe“) statt „+ Gruppen verwalten“, wird auf derselben Seite zum Eingabefeld; Enter legt an, Escape/leerer Blur bricht ab, leer/doppelt/Serverfehler inline; Such-, Sortier- und Tab-Zustand bleiben; strikte CSP, mobil getestet. Umbenennen/Löschen bleibt in den Einstellungen. [#16](https://github.com/daknoblo/transfer/pull/16)
- [x] **T-61** KI-Endpunkt im Foundry-Modus wie in ai-ui: `AZURE_RESOURCE_ID`, `AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET`, optional `AZURE_ENDPOINT`; Client-Credentials-Token (ohne SDK), Endpunkt und Deployments per ARM, Auswahl in den Einstellungen („Deployments aktualisieren“), Env hat Vorrang und ist gesperrt, manueller Modus (API-Key) bleibt ohne `AZURE_RESOURCE_ID`; deutsche Fehlertexte (fehlende Rolle „Cognitive Services OpenAI User“ bzw. „Reader“), keine Secrets in Antworten, Logs oder DB. [#16](https://github.com/daknoblo/transfer/pull/16)
- [x] **T-62** Auffindbarkeit der KI-Einstellungen: Zahnrad mit Text „Einstellungen“, Abschnittsnavigation (KI · Gruppen · Agenten), KI-Abschnitt zuerst. Der Link „KI einrichten“ im Formular „Neuer Eintrag“ wurde später wieder entfernt. [#16](https://github.com/daknoblo/transfer/pull/16)
- [x] **T-63** Compose (Listenform, optionale `AZURE_*`), `.env.example`, README-Abschnitt „KI-Titel“ (beide Modi, Rollen, derselbe Service Principal wie ai-ui), `docs/configuration.md`, `docs/api.md`, `docs/architecture.md`. [#16](https://github.com/daknoblo/transfer/pull/16)
- [ ] **T-64** *(Owner)* `AZURE_*` in die `.env` auf dem VPS eintragen und dem Service Principal auf der Ressource „Cognitive Services OpenAI User“ und „Reader“ zuweisen (siehe README „KI-Titel“).
- [ ] **T-65** *(optional)* Browser-Test für den Foundry-Modus der Einstellungsseite (heute decken Go-Tests mit Mock-Login/ARM/Chat die Logik ab; die Oberfläche wurde manuell mit Mock geprüft).

### Nachbesserung „Neuer Eintrag: Speichern, Gruppen-Labels, Formaterkennung, Bearbeiten“ ([#17](https://github.com/daknoblo/transfer/pull/17))

- [x] **T-66** Formular „Neuer Eintrag“: Link „KI einrichten“ entfernt; Absende-Knopf heißt „Speichern“ statt „Verschlüsselt speichern“.
- [x] **T-67** Gruppenauswahl im Formular und in der Detailansicht als Labels (Radio-Gruppe mit sichtbaren Labels, „Ohne Gruppe“ plus je Gruppe, aktives Label in der Akzentfarbe, per Tastatur bedienbar, mobil umbrechend) statt Dropdown; in der Detailansicht speichert der Wechsel sofort mit Bestätigung. Ohne Gruppen entfällt die Auswahl.
- [x] **T-68** Format „Automatisch erkennen“ als Standard: formatiertes Clipboard-HTML → Text mit Formatierung, deutliche Markdown-Merkmale → Markdown, Code-Merkmale → Quellcode mit Sprache, sonst reiner Text; Anzeige „Erkannt: …“, manuelle Wahl hat Vorrang, Sprache nur bei Quellcode sichtbar. Gemeinsame Regeln und Testfälle für Browser und Server (`internal/detect`), serverseitiger Fallback für `type: "auto"`.
- [x] **T-69** Detailansicht: Gruppen-Labels und Aktionsknöpfe auf einer Zeile (kein Label darüber), bei vielen Gruppen umbrechend, mobil unter dem Titel.
- [x] **T-85** Gespeicherte Einträge bearbeiten (nur Web-Oberfläche): Knopf „Bearbeiten“ neben „Eintrag löschen“, Formular „Eintrag bearbeiten“ mit allen Feldern, vorhandene Dateien entfernen und neue hinzufügen, Speichern überschreibt neu verschlüsselt (`PUT /api/entries/<id>`), Erstelldatum bleibt, „Geändert am“ in der Detailansicht, Titel wird beim Bearbeiten nie automatisch ersetzt, „Abbrechen“ führt zurück. MCP `update` bleibt draußen (T-90).

### Nachbesserung „Formular-Zeile, Sprache sichtbar, breitere Seite“ ([#18](https://github.com/daknoblo/transfer/pull/18))

- [x] **T-93** Sprache wieder immer sichtbar (Standard „Automatisch erkennen“, darunter „Erkannt: …“ wie beim Format); ist das Format sicher kein Quellcode (manuell Text, Markdown, Rich Text, Dateien oder erkannt), ist das Feld ausgegraut statt ausgeblendet, damit das Layout nicht springt. Bei leerem Editor und „Automatisch erkennen“ bleibt es aktiv.
- [x] **T-94** Format, Sprache und Gruppe stehen in einer Zeile mit Beschriftungen oben; die Gruppen-Labels im Formular sind kompakter (gleiche Höhe wie die Dropdowns) und umbrechen innerhalb ihrer Spalte, mobil stapelt sich die Zeile. Gilt auch für „Eintrag bearbeiten“. Detailansicht und Tabs der Übersicht bleiben unverändert.
- [x] **T-95** Inhaltsspalte breiter: 1280 px Inhalt statt 1120 px (CSS-Variable `--page-width`), Kopfzeile, Inhalt und Fußzeile fluchten auf allen Seiten; mobil unverändert.

### Nachbesserung „MCP-Limits für 1M Token Kontext“ ([#19](https://github.com/daknoblo/transfer/pull/19))

- [x] **T-96** Limits für Modelle mit 1 Mio. Token Kontext (≈ 4 MB Text): `TRANSFER_MCP_MAX_BYTES` Standard 4 MiB (Maximum 16 MiB), neu `TRANSFER_MCP_MAX_BODY_BYTES` (Standard 8 MiB wie im Gateway; Start bricht ab, wenn es kleiner als MAX_BYTES + 64 KiB ist), `upload_file`-Grenze daraus abgeleitet (6 242 304 Bytes bei 8 MiB), `create` höchstens 10 MiB (Eintragslimit). Timeout 25 s bleibt (Messung: unter 1 s), `search`/`list` unverändert (nur Zusammenfassungen). Tests und Doku angepasst.

### Nachbesserung „Agenten-Upload über das mcp-gateway“

- [x] **T-97** Agenten-Upload über das Gateway (E17): Upload-API (`init`/`status`/`chunk`/`complete`) zusätzlich auf dem internen MCP-Listener `:8102` unter `/api/agent/uploads/…` mit Pflicht `Authorization: Bearer <TRANSFER_MCP_TOKEN>` und `X-Upload-Ticket`, Host-Prüfung wie bei `/mcp`, eigenes Body-Limit (64 MiB), Chunk-Offset in der Query und Fortschritt im JSON-Body (das Gateway reicht nur `Content-Type`, `Content-Length` und `Retry-After` zurück). Die Route auf dem Web-Port ist **entfernt** (nur ein Weg). `prepare_upload` baut das curl-Skript aus `TRANSFER_AGENT_UPLOAD_URL` (ersetzt `TRANSFER_PUBLIC_URL`, die sonst nirgends gebraucht wurde); Skript mit `MCP_GATEWAY_CF_CLIENT_ID` / `_SECRET`, bricht ohne sie verständlich ab. Ohne die Variable meldet `prepare_upload` „Upload über das Gateway nicht eingerichtet“. Tests: interne API, Skript, Container-Smoke mit Reverse-Proxy als Gateway-Nachbildung. **Zurückgebaut nach Owner-Entscheidung 2026-12-16 (T-98).**

### Rückbau „Agenten-Upload per Skript“

- [x] **T-98** Owner-Entscheidung 2026-12-16 15:10: Der Agenten-Upload per Skript fällt komplett weg; Agenten laden nur noch mit `upload_file` hoch (bis ca. 5,95 MiB, Limits 4 MiB Text / 8 MiB Body bleiben), größere Dateien lädt der Owner im Browser hoch. Entfernt: Tool `prepare_upload`, Paket `internal/agent`, Upload-API `/api/agent/uploads/…` auf dem MCP-Port, `internal/store/agent.go` (Hilfsfunktionen für `upload_file` wanderten nach `pending.go`), `internal/web/agent.go` samt Einstellung „Agenten-Upload-Limit“ und Abschnitt „Agenten (MCP)“ der Einstellungsseite, `TRANSFER_AGENT_UPLOAD_URL`, `TRANSFER_UPLOAD_TOKEN_TTL`, `DefaultAgentUploadSize`, `AgentUploadMaxBody`, die Compose-/`.env`-Zeile, der Go-E2E-Test mit Mock-Gateway und der Container-Smoke gegen das Gateway-Image. Beim Öffnen der Datenbank wird die gespeicherte Einstellung `agent` gelöscht (Einträge und Dateien bleiben); unvollständige `upload_file`-Einträge werden beim Start gelöscht. Ist `TRANSFER_AGENT_UPLOAD_URL` noch gesetzt, wird sie ignoriert und nur im Log gewarnt. Beschreibung von `upload_file`, `create` und der MCP-Server-Hinweis sagen: Größere Dateien kann nur der Owner über die Weboberfläche hochladen. Das mcp-gateway baut parallel `/upload/…` und `upload_url` zurück.

### Nachbesserung „Foundry-Deployments wie in ai-ui erkennen“

- [x] **T-99** Deployment-Erkennung und Titel-Aufruf wie in ai-ui (Stand `origin/HEAD`, u. a. 3c321b7, 185450b, dabfffe): `internal/foundry/catalog.go` klassifiziert über eine explizite Profil-Tabelle (`modelProfiles`: GPT-4/5.x, GPT-5.5, GPT-5.6 Sol/Terra/Luna, GPT-6/6.2/6.3 Astra, o-Serie, Phi, Llama, Mistral, DeepSeek, Cohere, Grok); ARM-Capabilities sind nur Zusatzhinweis (`chatCompletion=true` bei unbekanntem Modell auf bekanntem Format macht es wählbar, `chatCompletion=false` sperrt auch ein bekanntes Profil). `instruct`-Modelle aus der Tabelle (phi-4-mini-instruct, Llama-…-instruct) sind wählbar; Embedding, Bild, Audio/Realtime, Pro/Codex, Anthropic, Batch und unbekannte Modelle ohne Chat-Metadaten bleiben „nicht wählbar“ mit deutschem Grund. GPT-6.x-, GPT-5.5- und GPT-5.6-Modelle gehen für Titel und „Verbindung testen“ über die Responses-API (`…/openai/v1/responses`, `reasoning.effort` so niedrig wie möglich, `max_output_tokens`, keine Temperatur), alle anderen unverändert über Chat Completions. Einstellungsseite: wählbare Deployments zuerst, nicht wählbare darunter ausgegraut mit Grund; ein gespeichertes Deployment wirkt ohne erneutes Speichern. **Neue Modelle müssen wie in ai-ui in `modelProfiles` (und ggf. `UsesResponses`) eingetragen werden.**

- [x] **T-100** Owner-Entscheidung 2026-12-17: Deployments wie in ai-ui über die **ganze Ressourcengruppe** finden (`internal/foundry/group.go`). `AZURE_RESOURCE_ID` bleibt der Anker (keine neue Variable); über ARM „Accounts – List By Resource Group“ werden alle OpenAI-/AIServices-Konten der Gruppe gelesen (je Konto eigener Endpunkt, höchstens 4 parallel, Zeitlimits, Wiederholungen bei vorübergehenden Fehlern, Paginierung nur im selben Pfad). Fehlt Reader auf der Gruppe oder fällt ein Konto aus, bleiben Anker und letzte gute Daten nutzbar (deutscher Hinweis in den Einstellungen). Deployments sind über Konto + Name eindeutig, die Auswahl speichert beides (Altbestand ohne Konto wird dem Anker bzw. dem eindeutigen Namen zugeordnet), der Chat-Aufruf geht an den Endpunkt des Kontos des Deployments, das Token nur an von ARM gemeldete Endpunkte der Gruppe; `AZURE_ENDPOINT` gilt nur für den Anker. Tests mit Mock-Login/ARM/Chat (Nachbar-Konto in anderer Region, gleicher Name in zwei Konten, 403 auf der Gruppenliste, ausfallendes Konto, Paginierung, Altbestand).
- [ ] **T-101** *(Owner)* Dem Service Principal **Reader auf der Ressourcengruppe** `rg-ddf6-resources` und „Cognitive Services OpenAI User“ auf jedem genutzten Konto (z. B. `ddf6-foundry-pl`) zuweisen; ohne Reader auf der Gruppe findet transfer nur das Konto aus `AZURE_RESOURCE_ID`.

### Nachbesserung „Als Bild kopieren“

- [x] **T-102** Knopf **„Als Bild kopieren“** in der Kopieren-Leiste der Detailansicht (Code, Markdown, Rich Text, Text; bei reinen Datei-Einträgen ausgeblendet). Rendert den **gesamten** angezeigten Inhalt (`#rendered`, auch den scrollenden Teil; Syntax-Hervorhebung, Zeilennummern, Schriften, Farben und Abstände wie angezeigt, Hintergrund = Karten-Hintergrund) mit `html-to-image` 1.11.13 (MIT, ins JS-Bundle eingebunden, kein CDN) als PNG und legt es per `navigator.clipboard.write([new ClipboardItem({"image/png": Promise})])` in die Zwischenablage (Promise direkt im Klick-Handler für Safari); Bestätigung „Bild kopiert.“. Auflösung mindestens 2x (sonst `devicePixelRatio`), Obergrenze 16384 px je Seite und 64 Mio. Bildpunkte (`image-model.js`; die Kürzung ist durch T-103 durch Teilbilder ersetzt), zu breiter Inhalt verringert den Maßstab. Ohne Bild-Zwischenablage (kein `ClipboardItem`, Firefox ohne Freigabe, Ablehnung durch den Browser) Fallback: PNG-Download unter dem Titel als Dateinamen. **CSP unverändert:** das Bild entsteht als `data:`-SVG (`img-src data:` ist schon erlaubt), Schriften sind Systemschriften (`skipFonts`), Stile werden über das CSSOM gesetzt. Tests: `image-model.test.js` und vier Playwright-Tests (Chromium mit Clipboard-Rechten, CSP-Verletzungen zählen als Fehler). Einschränkungen: Safari rendert SVG-Bilder beim allerersten Aufruf mitunter leer (ggf. erneut klicken); Webfonts und Fremdbilder gibt es unter der CSP nicht.

- [x] **T-103** „Als Bild kopieren“ teilt den Inhalt in **Teilbilder von höchstens 9.600 px Höhe** (`MAX_PART_PX` in `image-model.js`; Microsoft Teams schneidet eingefügte Bilder über 10.000 px ab, Browser legen nur ein Bild gleichzeitig in die Zwischenablage). Auflösung bleibt mindestens 2x; die Aufteilung ersetzt die Kürzung bei 16384 px, Obergrenze 20 Teile (`MAX_PARTS`) mit Hinweis. Passt alles in ein Bild, geschieht alles wie bisher (kein Zusatzknopf). Bei mehreren Teilen kopiert der Erstklick Teil 1 (Meldung „Bild 1 von N kopiert …“, Nummer markiert) und **direkt darunter** erscheinen Nummern-Knöpfe (Pills, `aria-label` „Bild 2 von 3 kopieren“); ein Klick kopiert genau dieses Teil („Bild 2 von 3 kopiert.“) und markiert die Nummer mit ✓. Zuschnitt an Zeilen-/Blockgrenzen (`image-render.js`): Code an Zeilen (Zeilennummern laufen im nächsten Bild weiter), Klartext an Zeilen, Markdown/Rich Text an Absätzen und Blöcken; nur ein einzelner Block, der selbst höher als ein Teil ist (z. B. ein sehr langer Absatz), wird – an Zeilenhöhen ausgerichtet – innerhalb des Blocks geschnitten. Die Teile entstehen aus einer ausgeblendeten, gekürzten Kopie des Inhalts (nur die Zeilen/Blöcke des Teils) und werden einmal erzeugt (Teil 1 zuerst, die übrigen im Hintergrund) und bis zur nächsten Kopie, einem anderen Eintrag oder einem Reload zwischengespeichert; jeder Nummern-Klick startet `navigator.clipboard.write` sofort im Klick-Handler mit einem `ClipboardItem` und dem (ggf. noch laufenden) Bild-Promise (Safari). Ohne Bild-Zwischenablage lädt die Nummer das Teil als „<Titel>-2von3.png“ herunter. Tests: `image-model.test.js` und Playwright (kurz = 1 Bild ohne Nummern; 400 Zeilen Code = mehrere Teile ≤ 9.600 px, fortlaufende Zeilennummern, Klick auf „2“; Markdown mit vielen Absätzen; Klartext und überlanger Absatz; > 20 Teile; Download-Fallback). Nicht umgesetzt: Zuschnitt auf die tatsächliche Inhaltsbreite (das Bild behält die Spaltenbreite).

### Nachbesserung „Für Teams kopieren“

- [x] **T-104** Knopf **„Für Teams kopieren“** in der Kopierleiste der Detailansicht (Code, Markdown, Rich Text, Text; bei reinen Datei-Einträgen ausgeblendet). Legt per `navigator.clipboard.write([new ClipboardItem({"text/html", "text/plain"})])` (Aufruf synchron im Klick-Handler, Safari) Teams-taugliches Teil-HTML und Klartext in die Zwischenablage; Bestätigung „Für Teams kopiert.“, bei Fehlern eine verständliche Meldung (kein Download). Umwandlung in `internal/web/src/teams-model.js` (DOM-frei, eigener toleranter Parser für das bereits serverseitig bereinigte HTML, Ausgabe nur aus einer Positivliste): `<p>`, `<br>`, `<h1>`–`<h3>` (tiefere Überschriften werden `<h3>`), `<b>`, `<i>`, `<s>`, `<a href>` nur http/https/mailto, `<ul>/<ol>/<li>` mit Verschachtelung (`start` bei `<ol>`), `<blockquote>`, `<hr>`, einfache `<table><tr><th>/<td>`, `<code>`, `<pre><code>` ohne Hervorhebungs-Spans (Tabs/Einrückung bleiben); keine `class`/`style`/`id`/Ereignis-Attribute, keine Skripte, Bilder (nur der Alt-Text) oder `data:`-/`javascript:`-Links. Markdown wird aus dem vorhandenen Server-HTML erzeugt, Aufgabenlisten als ☐/☑ vor dem Text (dafür lässt die Bereinigung in `internal/render` jetzt `<input type="checkbox" checked disabled>` durch; die Detailansicht zeigt dadurch die Kästchen); Code als ein `<pre><code>`-Block mit fetter Titelzeile „Titel (Sprache)“; Rich Text wie Markdown; Text mit Absätzen, `<br>`, erhaltener Einrückung (geschützte Leerzeichen) und URLs als Links.
- [x] **T-104a** **Teams-Nachrichtenlimit** (Microsoft Learn „Limits and specifications for Microsoft Teams“, geprüft 2026-12-18): Die Seite nennt heute **ca. 100 KB je Chat-/Kanalbeitrag** (80 KB für sichere Zustellung empfohlen) und 24 KB für E-Mails an einen Kanal; frühere Fassungen nannten ca. 28 KB je Nachricht. Auf Wunsch des Owners bleibt es beim vorsichtigen Wert: `TEAMS_MESSAGE_LIMIT` = 28 KB (darüber wird geteilt), `TEAMS_PART_LIMIT` = 24 KB HTML je Teil (jeweils UTF-8-Bytes). Geteilt wird an Block-, Listenpunkt- und Tabellenzeilengrenzen (Tabellenkopf wird je Teil wiederholt, `<ol start>` zählt weiter), Codeblöcke nur an Zeilengrenzen (nur eine einzelne Zeile über dem Limit wird in der Zeile geteilt); jeder Teil ist ein geschlossener, gültiger Block, Überschriften und Titelzeile bleiben beim folgenden Block. Jeder Teil beginnt mit „(Teil n/m)“. Teil 1 wird sofort kopiert, darunter erscheinen dieselben Nummern-Knöpfe wie bei „Als Bild kopieren“ (`aria-label` „Teil 2 von 3 kopieren“, Meldung „Teil 2 von 3 kopiert.“, ✓ bei kopierten Teilen). Die Konstanten lassen sich anheben, wenn die Owner-Vorgabe wegfällt.
- [x] **T-105** Übersicht (Owner-Wunsch 2026-12-18): Erstelldatum rechts **über** der Größe (beide rechtsbündig, vertikal mittig; Datum normal, Größe kleiner/grau; bleibt auch bei Sortierung nach Ablaufdatum; mobil bleibt die Zeile einzeilig je Block, der Titel wird gekürzt). Die Meta-Zeile unter dem Titel zeigt nur noch Format, Gruppe, Ablaufdatum (und unvollständige Uploads). Der Knopf „Löschen“ je Zeile entfällt; einzelne Einträge löscht man nur in der geöffneten Notiz („Eintrag löschen“ unverändert), die Mehrfachauswahl mit „Auswahl löschen“ bleibt. Playwright-Test „list rows show the creation date above the size …“.
- [x] **T-106** Übersicht (Owner-Wunsch 2026-12-18): Das Erstelldatum rechts ist **relativ und fett** statt absolut, das genaue Datum („18.12.2026, 14:17“) steht im Tooltip. Stufen (lokale Zeitzone des Browsers, Kalendertage): unter 1 Min. und Zukunft „gerade eben“ · „vor 1 Minute“/„vor 27 Minuten“ · heute „vor 1 Stunde“/„vor 2 Stunden“ · Kalendertag gestern „Gestern, 14:17“ (auch unter 24 h nach Mitternacht) · 2–6 Tage „vor 3 Tagen“ · ab 7 Tagen „08.12.2026“ **mit Jahr** (eindeutig über den Jahreswechsel, kein Sonderfall je Jahr; die Zeile hat Platz). Umsetzung: `<time class="entry-created" datetime="ISO" title="genaues Datum" aria-label="Erstellt am …">` (CSP-konform, kein Inline-JS; `time` hat die ARIA-Rolle `time` und darf benannt werden), Text aus `internal/web/src/date-model.js`, Auffrischung per `setInterval` jede Minute und bei Rückkehr zum Tab, ohne die Liste neu zu laden. Die Liste entsteht im Browser; ohne JS gibt es sie ohnehin nicht, daher kein serverseitiger Fallback. Größe darunter unverändert, nicht fett; Detailansicht unverändert absolut. Tests: `date-model.test.js` (alle Stufen, Singular/Plural, Gestern über Mitternacht, Monats-/Jahreswechsel, feste Uhr, zeitzonenunabhängig), Playwright „list rows show a bold relative creation date …“ (fett, `title`/`aria-label`/`datetime`, Aktualisierung per `page.clock`).
- Tests: `teams-model.test.js` (Markdown mit Überschriften/Listen/Tabelle/Code/Links/Zitat/Aufgabenliste, Rich Text mit Styles, Code mit Tabs, gefährliche Links, keine class/style-Attribute, Aufteilung: Größe, geschlossene Blöcke, Reihenfolge), Go-Test für die Kästchen, drei Playwright-Tests (Zwischenablage mit `text/html` und `text/plain`, Nummern-Knöpfe bei langem Inhalt, Fehlermeldung; CSP-Verletzungen zählen als Fehler). Einschränkungen: Teams übernimmt beim Einfügen **keine Syntax-Hervorhebung** (dafür „Als Bild kopieren“); wie Teams Tabellen, verschachtelte Listen und `<ol start>` im Eingabefeld darstellt, entscheidet der Teams-Client; Teile sind getrennte Nachrichten, ein über Teile geteilter Listenpunkt beginnt im nächsten Teil als neuer Punkt.

### Epic „Umbenennung transfer → paster → mcp-pastebin“

Owner-Entscheidung: vollständige Umbenennung mit Übergang für bestehende Installationen. Nach dem Zwischennamen **paster** (T-107–T-111, nur auf `develop` veröffentlicht, nie auf `main`) wählte der Owner am 2026-12-21 den endgültigen Namen **mcp-pastebin** für App und Repo (T-112, T-113).

- [x] **T-107** Namen in Oberfläche, Go-Modul, Binary, MCP-Identität, Compose-Beispiel (Netzwerk-Alias `transfer`), CI und Dokumentation von transfer auf paster; `develop` → `ghcr.io/daknoblo/paster:dev`.
- [x] **T-108** Konfiguration mit Rückfall auf die alten Namen: das neue Präfix gewinnt; Passphrase und MCP-Token mit **unterschiedlichen** Werten unter mehreren Namen verweigern den Start (ohne Werte im Fehler oder Log); das Log nennt genutzte und überlagerte Legacy-Namen (nur Namen). Keine neuen Pflicht-Secrets; das Image setzt keine `*_ADDR`/`*_DATA_DIR`-Standards, die alte Werte überschreiben würden.
- [x] **T-109** Daten unverändert: `./appdata`, `transfer.db`, `vault.json`, `blobs/`, `.lock` und die Kryptoformate (`transfer:…`-Kontexte, `TRS1`) behalten ihre Namen; kein Kopieren, Umbenennen, Neuinitialisieren. Die Header `X-Transfer-Request` und `X-Paster-Request` werden weiter akzeptiert.
- [x] **T-110** Tests: Konfiguration (Vorrang, Rückfall, Konflikt ohne Secret-Ausgabe), Hosts, Header, Container-Smoke (Compose mit alter und neuer `.env`, Upgrade und Rückweg auf demselben Volume, Konflikt beim Start), Browser-Tests.
- [x] **T-111** GitHub-Repo `daknoblo/transfer` → `daknoblo/paster` umbenannt (Owner, gleiche Repo-ID).
- [x] **T-112** Endgültiger Name **mcp-pastebin**: Repo `daknoblo/mcp-pastebin` (Owner, gleiche Repo-ID), Go-Modul `github.com/daknoblo/mcp-pastebin`, `cmd/mcp-pastebin`, Binary/Container/Dienst `mcp-pastebin`, Image `ghcr.io/daknoblo/mcp-pastebin` (`develop` → ausschließlich `:dev`, `main` → `:latest`, Tags `X.Y.Z`), Release-Titel „mcp-pastebin X.Y.Z“, UI/Titel/Footer, MCP-Serveridentität, Compose-Beispiel (`mcp-pastebin:latest`, Netzwerk-Aliase `paster` und `transfer`), README-Badges, `SECURITY.md`, Doku.
- [x] **T-113** Konfiguration `MCP_PASTEBIN_<NAME>` (gleiche Suffixe wie bisher, inkl. `_FILE`); `PASTER_*` und `TRANSFER_*` bleiben Rückfall (Priorität `MCP_PASTEBIN_*` > `PASTER_*` > `TRANSFER_*`); MCP-Hosts `mcp-pastebin`, `paster`, `transfer`; Header `X-Mcp-Pastebin-Request` (alte Header weiter akzeptiert). Upgrade und Rückweg aus beiden Vorgängern (Datei, Bearbeiten, MCP, alte Compose) geprüft. Die alten Pakete `transfer` und `paster` bleiben für den Rückweg bestehen. Offen beim Owner: Gateway-Backend auf `mcp-pastebin` umstellen, Hostname/DNS, Paketsichtbarkeit.

### Version 1.0.0: Stabilität, Sicherung, MCP

- [x] **T-114** Übertragungen blockieren nichts mehr: Uploads und Downloads laufen ohne globale Sperre; gelöschte Dateien verlassen die Platte nach dem letzten Leser. Ersetzt die frühere Festlegung „Lesesperre während des Downloads“ (sie hielt zusammen mit dem Aufräumjob die ganze App an).
- [x] **T-115** Sicherer Start: fehlende oder leere `transfer.db` neben vorhandenen Daten verhindert den Start; unbekannte Dateien wandern für 30 Tage nach `blobs/.orphaned`; fehlende Teile betreffen nur die eine Datei; das Log nennt den Umfang des Bestands.
- [x] **T-116** Sicherung im laufenden Betrieb: Einstellungen, „Sicherung herunterladen“, bzw. `GET /api/backup` (erledigt T-84).
- [x] **T-117** Anfragen mit Cloudflare-Service-Token erreichen nur `GET /` und `/healthz` (für die Erreichbarkeitsprüfung). Ergänzt E17.
- [x] **T-118** Log: Status, `duration_ms` und fester Fehlergrund; die Startseite, `/healthz` und Dateien der Oberfläche erscheinen nur bei Fehlern.
- [x] **T-119** MCP: `offset`/`next_offset` für `get`, `get_file`, `list`, `search`; `enum` in den Schemas; Fehler nennen Gruppen und base64-Ursache; `upload_file` liefert `sha256` und `encoding`.
- [x] **T-120** Quellcode über 512 KiB ohne Hervorhebung (4 MiB: vorher 10 s, 108 MiB Antwort, fast 700 MB Speicher).
- [x] **T-121** Browser-Upload setzt nach Unterbrechungen selbst fort (bis zu fünf Versuche ohne Fortschritt).
- [x] **T-122** Version in `internal/version/VERSION`; eine neue Nummer auf `main` erzeugt Release und Image-Tag (erledigt T-82). Dependabot zielt auf `develop`; Pushes werden nur noch im Release-Lauf geprüft.

### Später

- [ ] **T-80** Passphrase-Rotation bzw. Migration (Export/Import); fehlt bewusst im MVP, Passphrase-Wechsel per Umgebung rotiert **nicht**.
- [ ] **T-81** Unabhängiges Krypto-Review (Argon2id-Parameter, `TRS1`-Stream-Format, AAD-Bindung).
- [x] **T-82** GitHub-Releases und Versionierung (heute keine Releases, nur Image-Tags aus `main`/`develop`); Ergänzung zur Version im Footer (T-13), Changelog.
- [ ] **T-83** Bild-/Dateivorschau (Bilder, PDF) in der Liste.
- [x] **T-84** Verschlüsseltes Backup/Export des Datenverzeichnisses als Werkzeug im Container.
- [ ] **T-86** Bereichs-/Resume-Downloads (heute nicht unterstützt).
- [ ] **T-87** Gruppen als „nicht über MCP sichtbar“ markieren (heute sehen Agenten alles, E16).
- [ ] **T-88** Teilen-Links – **bewusst nicht** (E2). Nur aufnehmen, falls der Owner die Entscheidung ändert.
- [ ] **T-90** MCP `delete` (mit Titelbestätigung) und `update` – vom Owner nicht verlangt; Bearbeiten (T-85) gibt es bisher nur in der Web-Oberfläche, `update` über MCP bleibt ausdrücklich draußen.
- [x] **T-91** ~~Eigener Upload-Hostname und -Listener nur für `/api/agent/…`~~ erledigt durch den Rückbau des Agenten-Uploads (T-98).
- [~] **T-92** ~~Dateien größer als das Agenten-Limit per curl-Skript mit Chunk-Wiederaufnahme~~ **entfällt** (T-98): Größere Dateien lädt der Owner im Browser hoch.

## Voraussetzungen

- [ ] **Cloudflare Access** schützt den Hostnamen von transfer vor dem ersten produktiven Start (außerhalb des Repos, cloudflare-config); der transfer-Hostname braucht kein Service-Token (E17).
- [ ] **mcp-gateway** läuft mit Admin-Oberfläche und kann das Backend `mcp-pastebin` (bisher `transfer`) im Netz `docker_global` erreichen (T-51); Stand: Gateway-MVP auf `develop`.
- [ ] **Gruppen-PR** (T-10) gemergt, bevor das MCP-Epic beginnt.
- [ ] **Passphrase sichern**, getrennt vom Backup des Datenverzeichnisses: verloren = Daten verloren.

## Offene Fragen

Die zwei Fragen (Service-Token-Reichweite, `transfer-cli`) sind beantwortet: kein Service-Token am transfer-Hostnamen (E17), kein `transfer-cli` (E19). Alles andere ist
entschieden (E1–E19) oder steht unter „Später“.
