# Backlog – transfer

Stand: 2026-12-15 · Status: MVP und Betriebsgrundlage fertig, Epic „Organisation & Komfort“ in Arbeit, Epic „transfer über MCP“ als Vorschlag, Fragen an den Owner offen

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
  (`TRANSFER_PASSPHRASE` aus `.env`).
- Cloudflare Access schützt den gesamten Hostnamen; die App selbst hat **keinen Login**.
- Repo `daknoblo/transfer` ist **öffentlich**, `main` per Ruleset geschützt (nur über PR).
  CI (Go, Browser-Tests, Container-Smokes), CodeQL, Dependabot und Release nach ghcr.io
  (`main`, `develop`, Versionstags) laufen.
- Noch **keine GitHub-Releases**, noch keine Gruppen, kein KI, keine MCP-Schnittstelle.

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
| E10 | Technik | Go 1.26+, `net/http`, `html/template` und schlichtes CSS statt templ/Tailwind; einziger JS-Build ist das eingecheckte CodeMirror-/DOMPurify-Bündel; alles lokal, kein CDN. Distroless, Nicht-root (UID/GID 65532), amd64 und arm64. |

## Sicherheit

- Cloudflare Access vor dem Hostnamen; Origin nur über `127.0.0.1` bzw. `docker_global` erreichbar, nie ungeschützt veröffentlichen.
- Strikte CSP (Skripte nur extern und same-origin), Same-Origin-Schutz und `X-Transfer-Request` für alle ändernden Requests, zufällige 128-Bit-IDs, keine Pfade aus Nutzereingaben.
- Logs ohne Inhalte, Suchbegriffe, Titel, Dateinamen und Passphrase. `CF-Connecting-IP` nur fürs Log.
- Das Krypto-Format ist getestet, aber **nicht unabhängig geprüft** (siehe T-81).
- Für MCP gelten zusätzliche Regeln, siehe Epic „transfer über MCP“.

## Backlog

### Erledigt

- [x] **T-00** Repo `daknoblo/transfer` angelegt (öffentlich), Ruleset `protect-default-branch` auf `main`, Dependabot (gomod, npm, docker, github-actions).
- [x] **T-01** MVP: verschlüsselte Text-/Dateiablage mit Code, Markdown, Rich Text, Text und Dateien; Suche, Sortierung, Einzel-/Mehrfachlöschen, Ablaufdatum; CI, CodeQL, Release nach ghcr.io. [#1](https://github.com/daknoblo/transfer/pull/1)
- [x] **T-02** Minimale Compose-Datei mit sicheren Image-/App-Defaults (`TZ`, `TMPDIR`, eingebettete Zeitzonen). [#6](https://github.com/daknoblo/transfer/pull/6)
- [x] **T-03** Compose nach Owner-Vorlage (`127.0.0.1:8101`, `./appdata`, `docker_global`) und `container-init` statt manuellem `chown`; Shutdown in 5 s. [#7](https://github.com/daknoblo/transfer/pull/7)
- [x] **T-04** Repo-Standard: MIT-`LICENSE`, `SECURITY.md`, `.npmrc` mit öffentlicher Registry (behebt Dependabot-Fehler bei npm). [#10](https://github.com/daknoblo/transfer/pull/10)
- [x] **T-05** Dependabot-Updates: `actions/upload-artifact` 7 [#2](https://github.com/daknoblo/transfer/pull/2), `docker/login-action` 4.8.0 [#3](https://github.com/daknoblo/transfer/pull/3), `golang.org/x/net` 0.63.0 [#4](https://github.com/daknoblo/transfer/pull/4), `github/codeql-action` 4.39.5 [#5](https://github.com/daknoblo/transfer/pull/5), `actions/setup-node` 7 [#8](https://github.com/daknoblo/transfer/pull/8), `golang.org/x/crypto` 0.60.0 [#9](https://github.com/daknoblo/transfer/pull/9).

### Epic „Organisation & Komfort“ (in Arbeit, anderer Worker)

- [ ] **T-10** *(in Arbeit)* Gruppen: in den Einstellungen anlegen, umbenennen, löschen; Tabs zwischen Suche und Liste zum Filtern; Gruppe je Eintrag wählbar.
- [ ] **T-11** *(in Arbeit)* KI: Endpunkt in den Einstellungen (wie waim/enhancer/forecast-tool) und KI-generierter Titel beim Einfügen.
- [ ] **T-12** *(in Arbeit)* Formular-Layout: Sprache/Format unter dem Titel, „Textdatei einlesen“ neben dem Titel.
- [ ] **T-13** *(in Arbeit)* Version im Footer.

### Epic „transfer über MCP“ (Vorschlag, wartet auf Owner-Antworten)

Agenten (Copilot CLI, VS Code, Claude, Orca …) sollen Einträge **suchen, lesen und
anlegen**. transfer wird dafür ein **Backend des mcp-gateway** mit Namensraum
`transfer_…`, nach demselben Muster wie `vault_…`.

```
Client (Copilot CLI, VS Code …)
   │  transfer_search(query="nginx", group="Server")
   ▼
mcp-gateway  https://mcp-gateway-cloud.ddf6.de/mcp
   │  Cloudflare Service-Token + Bearer-Token der Clients
   │  internes Docker-Netz docker_global, internes Token je Backend
   ▼
transfer  http://transfer:8102/mcp   (nur wenn TRANSFER_MCP_TOKEN gesetzt ist)
```

#### Einbettung in die MCP-Architektur

Nach [mcp-gateway](https://github.com/daknoblo/mcp-gateway) (Backlog, README auf `develop`):

- Das Gateway ist der **einzige externe MCP-Endpunkt** (`/mcp`, Cloudflare Access mit Service-Token plus Bearer-Token, Host-/Origin-Prüfung). Backends hängen nur im internen Docker-Netz und tragen ein **eigenes internes Token** (`Authorization: Bearer …`). Header der Clients werden nie weitergereicht.
- Das Gateway setzt Namensräume davor: Tool `search` im Backend `transfer` heißt für Clients `transfer_search`. Backends werden in der Admin-Oberfläche des Gateways (`/admin`) eingetragen, ohne Neustart.
- Das Gateway begrenzt Requests auf **1 MiB** (`MCP_GATEWAY_MAX_BODY_BYTES`), Backend-Aufrufe auf **30 s** und 600 Anfragen/min. Das bestimmt, was für Dateien realistisch ist (siehe unten).
- transfer ist schon im Netz `docker_global`; das Gateway erreicht es dort ohne neue Veröffentlichung. Cloudflare Access und Traefik von transfer bleiben unberührt, weil MCP nicht über den Web-Hostnamen läuft.

#### Technik (Vorschlag)

| Thema | Vorschlag |
|---|---|
| SDK | Offizielles **Go-SDK** `github.com/modelcontextprotocol/go-sdk`. Stand 2026-12-15: **v1.9.1** (2026-12-07; davor v1.9.0, v1.8.0). Unterstützt die Spezifikation **2026-07-28** (ab v1.7.0) sowie 2025-11-25, 2025-06-18, 2025-03-26, 2024-11-05, verlangt Go 1.26 (wie `go.mod` von transfer). mcp-vault plant ebenfalls v1.9.x. Gepinnt, Updates per Dependabot. |
| Transport | **Streamable HTTP**, zustandslos (`StreamableHTTPOptions{Stateless: true}`): keine Sitzung, kein `Mcp-Session-Id`, GET/DELETE → 405. Passt zum zustandslosen FastMCP-4-Gateway. |
| Ort | Im **bestehenden Binary**, kein zweiter Container. Der Store ist durch Dateisperre und den Schlüssel im Prozess exklusiv; ein zweiter Prozess könnte die Daten weder öffnen noch entschlüsseln. |
| Listener | **Zweiter Listener** `TRANSFER_MCP_ADDR` (Standard `:8102`), im Compose **nicht veröffentlicht**. Damit ist `/mcp` weder über Traefik noch über den Cloudflare-Hostnamen erreichbar. Pfad `/mcp`. |
| Schalter | `TRANSFER_MCP_TOKEN` (oder `_FILE`, aus `.env`), mindestens 32 Byte, Vergleich in konstanter Zeit. **Ohne Token ist MCP aus** (kein Listener). Zu kurzes Token = Startfehler. |
| Schreiben | `TRANSFER_MCP_WRITE=1` schaltet schreibende Tools ein; Standard aus (nur wenn der Owner Schreiben will, siehe Fragen). |
| Limits | `TRANSFER_MCP_MAX_BYTES` (Standard 262144 = 256 KiB je Lese-/Schreib-Antwort bzw. -Eingabe), Request-Body ≤ 1 MiB, Rate-Limit (Standard 120 Anfragen/min), Timeout je Aufruf unter den 30 s des Gateways. |
| Host/Origin | Erlaubte Hosts konfigurierbar (Standard `transfer`, `localhost`, `127.0.0.1`), da der Aufruf aus dem Docker-Netz kommt. |
| Compose | Eine Zeile mehr in `environment` (`TRANSFER_MCP_TOKEN`); Port 8102 bleibt unveröffentlicht. |

#### Tools (Vorschlag)

Namen im Backend; Clients sehen sie mit Präfix `transfer_`. Alle Ausgaben sind
strukturiert (JSON) und enthalten **nur Treffer, die nicht abgelaufen sind**.

| Tool | Art | Eingabe | Ausgabe |
|---|---|---|---|
| `search` | lesen | `query` (Pflicht; Titel, Text, Dateinamen), `group`, `type` (`code`/`markdown`/`rich`/`text`/`files`), `limit` (Standard 20, max. 100) | Zusammenfassungen: `id`, `title`, `type`, `language`, `group`, `created`, `expires`, `size`, Dateianzahl. **Keine Inhalte** im Treffer. |
| `list` | lesen | `group`, `type`, `sort` (`created`/`size`/…), `limit` | wie `search`, neueste zuerst |
| `list_groups` | lesen | – | Gruppen mit Anzahl der Einträge (nach T-10) |
| `get` | lesen | `id`, optional `max_bytes` | Metadaten, `content` **byte-genau** als Text (Rich Text: gespeicherter, sanitisierter HTML-Quelltext), Dateiliste. Über dem Limit: `truncated=true`, `total_bytes` und Fehlerhinweis statt stillem Abschneiden. |
| `create` | schreiben | `title`, `content`, `type` (`text`/`code`/`markdown`), `language`, `group`, `expires` | `id` und Pfad `/entry/<id>`. Legt immer neu an, überschreibt nie. |
| `delete` | schreiben, destruktiv | `id`, `confirm_title` (muss dem Titel entsprechen) | Bestätigung; löscht Eintrag samt Dateien. Optional (Frage 1). |
| `update` | schreiben | `id`, geänderte Felder | Setzt voraus, dass transfer überhaupt Bearbeiten kann (heute nicht, siehe T-85). Zurückgestellt. |
| `get_file` | lesen | `id`, `file_id`, optional `max_bytes` | Metadaten immer. Inhalt nur bis zum Limit: Text als UTF-8, sonst Base64. Größere Dateien: nur Metadaten plus Hinweis auf die Web-Oberfläche. |
| `upload_file` | schreiben | `id` (bestehender Eintrag), `name`, `text` oder `content_base64` | Dateimetadaten. Nur kleine Dateien bis zum Limit. |

Annotationen setzen (`readOnlyHint`, `destructiveHint`), damit Clients Schreib-Tools
gesondert bestätigen lassen können.

#### Dateien über MCP: Bewertung

**5 GiB über MCP sind unrealistisch.** Jede Datei, die ein Agent liest, landet als Text
oder Base64 (+ 33 %) **im Modell-Kontext**, und das Gateway lässt nur 1 MiB je Request
und 30 s je Aufruf zu. Selbst 10 MiB sind als Tool-Ergebnis unbrauchbar (Kontextfenster,
Kosten, Zeitlimit).

- **Lesen:** Metadaten (Name, Größe, Datum) immer. Textdateien bis zum Limit (Standard 256 KiB) als Text; Binärdateien nur bis zum Limit als Base64, sonst Metadaten. Das deckt Logs, Konfigurationen und kleine Skripte ab.
- **Schreiben:** nur kleine Dateien bis etwa 512 KiB (Base64 passt dann unter das 1-MiB-Request-Limit des Gateways). Größere Dateien bleiben in der Web-Oberfläche (50-MiB-Chunks, fortsetzbar).
- **Echter Großtransfer** wäre nur mit einem eigenen Weg am MCP vorbei sinnvoll (z. B. Kommandozeilenwerkzeug `transferctl` über Cloudflare Service-Token, vgl. `quizctl`), siehe T-86. Das ist **nicht** Teil des MCP-Epics.

#### Sicherheit

- **Inhalte gehen im Klartext in den Modell-Kontext** und in die Sitzungsprotokolle des Clients (und ggf. des Modellanbieters). Einträge, die Zugangsdaten enthalten (jemand fügt Tokens ein), werden damit auch weitergegeben. Das ist die eigentliche Abwägung dieses Epics; die Verschlüsselung ruhender Daten (E3) hilft hier nicht. Hinweis gehört in die Doku (T-53) und in die Tool-Beschreibung.
- **Prompt-Injection:** Inhalte eines Eintrags sind Daten, keine Anweisungen. Ausgabe klar als Daten kennzeichnen; schreibende Tools nur mit `TRANSFER_MCP_WRITE`, `delete` mit Titelbestätigung.
- **Lesen und Schreiben getrennt:** Standard nur lesend; Schreib-Tools werden ohne Schalter gar nicht registriert.
- **Audit-Log:** Zeit, Tool, Eintrags-ID, Ergebnis, Dauer, Bytes – **nie** Titel, Suchbegriffe, Dateinamen, Argumente oder Inhalte.
- **Limits:** Größe je Antwort/Eingabe, Request-Body, Rate-Limit, Timeout. Suche liefert höchstens 100 Treffer ohne Inhalte.
- **Zugang:** eigenes Bearer-Token (konstante Zeit, ≥ 32 Byte, nie loggen), getrennt vom Gateway-Token der Clients; Port nicht veröffentlicht; Host-/Origin-Prüfung; Start ohne Token = MCP aus.
- **Keine Teilen-Links:** MCP erzeugt nie URLs mit Zugriffsrecht (E2).

#### Aufteilung

**Epic 1 – MCP lesend (MVP)**

- [ ] **T-20** Konfiguration: `TRANSFER_MCP_TOKEN` (`_FILE`), `TRANSFER_MCP_ADDR`, `TRANSFER_MCP_MAX_BYTES`, Validierung mit klaren Startfehlern; ohne Token kein Listener.
- [ ] **T-21** MCP-Server im Binary: go-sdk v1.9.x gepinnt, Streamable HTTP zustandslos, zweiter Listener, Pfad `/mcp`, Bearer-Prüfung (konstante Zeit), Host-/Origin-Prüfung, Body- und Rate-Limit, Timeouts.
- [ ] **T-22** Tools `search`, `list`, `get` (byte-genau, Größenlimit mit `truncated`), `list_groups` (nach T-10); Annotationen `readOnlyHint`.
- [ ] **T-23** Audit-Log ohne Inhalte (siehe Sicherheit).
- [ ] **T-24** Tests: Auth (fehlend/falsch/richtig), Limits, Rate-Limit, Byte-Treue (Tabs, CRLF, BOM), abgelaufene Einträge → 404, nichts davon im Log; Integrationstest mit go-sdk-Client.

**Epic 2 – MCP schreibend (optional, Schalter)**

- [ ] **T-30** `TRANSFER_MCP_WRITE=1` schaltet Schreib-Tools ein; Standard aus.
- [ ] **T-31** `create` (Titel, Inhalt, Typ `text`/`code`/`markdown`, Sprache, Gruppe, Ablaufdatum); gleiche Prüfungen wie die Web-API (10 MiB Text, Titel 1024 Byte, Sanitizing).
- [ ] **T-32** `delete` mit Titelbestätigung (nur falls der Owner Löschen will).
- [ ] **T-33** `update` (zurückgestellt, braucht T-85).

**Epic 3 – Dateien über MCP**

- [ ] **T-40** `get_file`: Metadaten immer, kleine Dateien als Text/Base64 bis `TRANSFER_MCP_MAX_BYTES`, sonst Hinweis auf die Web-Oberfläche.
- [ ] **T-41** `upload_file` für kleine Dateien (bis ≈ 512 KiB) an bestehenden Eintrag; nur mit Schreib-Schalter.
- [ ] **T-42** Klare Fehlermeldungen für zu große Dateien (Größe, Limit, Verweis auf Web-Oberfläche); Test mit Datei über dem Limit.

**Epic 4 – Gateway, Doku, Client**

- [ ] **T-50** Compose-Beispiel: `TRANSFER_MCP_TOKEN` in `environment`, Port 8102 bewusst nicht veröffentlicht.
- [ ] **T-51** Backend im Gateway eintragen (Admin-Oberfläche): Namensraum `transfer`, URL `http://transfer:8102/mcp`, internes Token.
- [ ] **T-52** Gateway-Limits prüfen (Body 1 MiB, Timeout 30 s); nur anheben, wenn Owner größere Dateien will (Frage 2).
- [ ] **T-53** `docs/mcp.md` und README-Abschnitt (Deutsch): Tools, Konfiguration, Sicherheitsmodell inkl. Klartext im Modell-Kontext, Client-Beispiel für `~/.copilot/mcp-config.json` mit den drei Headern (`CF-Access-Client-Id`, `CF-Access-Client-Secret`, `Authorization: Bearer …`).
- [ ] **T-54** Ende-zu-Ende-Test über das Gateway (suchen, lesen, anlegen) mit Stub-Gateway im CI.

#### Offene Fragen an den Owner (mit Empfehlung)

1. **Nur lesen oder auch schreiben/löschen?**
   Empfehlung: **MVP nur lesend**. Danach `create` hinter dem Schalter `TRANSFER_MCP_WRITE`. **Kein `delete` und kein `update` über MCP**: Löschen bleibt in der Web-Oberfläche, und transfer kann gespeicherte Einträge heute gar nicht bearbeiten.
2. **Dateien über MCP – ja/nein, bis zu welcher Größe?**
   Empfehlung: **Ja, aber klein.** Metadaten immer, Inhalt nur bis **256 KiB** (Text oder Base64) lesen; Hochladen höchstens ≈ **512 KiB** und erst nach dem Schreib-Schalter. Große Dateien (bis 5 GiB) nicht über MCP: Gateway-Limit 1 MiB je Request, 30 s Timeout und der Modell-Kontext machen das unbrauchbar. Für Großes bei Bedarf später ein eigenes CLI (T-86).
3. **Endpunkt im transfer-Binary oder eigener Container?**
   Empfehlung: **im Binary, auf zweitem, nicht veröffentlichtem Listener** (`:8102`, Pfad `/mcp`). Ein eigener Container könnte die verschlüsselten Daten nicht öffnen (Dateisperre, Schlüssel nur im Prozess) und müsste über die Web-API gehen.
4. **Parameter bei `create`: Gruppe und Ablauf?**
   Empfehlung: `group` nur als **Name einer bestehenden Gruppe** (unbekannt → Fehler, nichts wird automatisch angelegt; leer = ohne Gruppe). `expires` optional als absoluter RFC-3339-Zeitpunkt **oder** relative Dauer (`7d`); **Standard nie**, wie in der Web-Oberfläche. Typen nur `text`, `code`, `markdown` (kein Rich Text), `language` optional.
5. **Sollen alle Einträge für Agenten sichtbar sein?**
   Empfehlung: **Ja, ohne Trennung** (wie beim Gateway und mcp-vault: wer das Gateway erreicht, sieht alles), aber mit dem Hinweis, dass Inhalte im Klartext in den Modell-Kontext gehen. Optional später: Gruppen als „nicht über MCP“ markieren (T-87).
6. **Namensraum und Reihenfolge?**
   Empfehlung: Namensraum **`transfer`** (Tools `transfer_search` …). Beginnen, sobald Gruppen (T-10) gemergt sind, damit `group` von Anfang an funktioniert; bis dahin ohne Gruppenfilter.

### Später

- [ ] **T-80** Passphrase-Rotation bzw. Migration (Export/Import); fehlt bewusst im MVP, Passphrase-Wechsel per Umgebung rotiert **nicht**.
- [ ] **T-81** Unabhängiges Krypto-Review (Argon2id-Parameter, `TRS1`-Stream-Format, AAD-Bindung).
- [ ] **T-82** GitHub-Releases und Versionierung (heute keine Releases, nur Image-Tags aus `main`/`develop`); Ergänzung zur Version im Footer (T-13), Changelog.
- [ ] **T-83** Bild-/Dateivorschau (Bilder, PDF) in der Liste.
- [ ] **T-84** Verschlüsseltes Backup/Export des Datenverzeichnisses als Werkzeug im Container.
- [ ] **T-85** Gespeicherte Einträge bearbeiten (heute nicht möglich; Voraussetzung für MCP `update`).
- [ ] **T-86** Kommandozeilenwerkzeug `transferctl` für große Dateien (Upload in 50-MiB-Chunks über Cloudflare Service-Token), vgl. `quizctl`.
- [ ] **T-87** Gruppen als „nicht über MCP sichtbar“ markieren.
- [ ] **T-88** Bereichs-/Resume-Downloads (heute nicht unterstützt).
- [ ] **T-89** Teilen-Links – **bewusst nicht** (E2). Nur aufnehmen, falls der Owner die Entscheidung ändert.

## Voraussetzungen

- [ ] **Cloudflare Access** schützt den Hostnamen von transfer vor dem ersten produktiven Start (außerhalb des Repos, cloudflare-config).
- [ ] **mcp-gateway** läuft mit Admin-Oberfläche und kann das Backend `transfer` im Netz `docker_global` erreichen (Epic 4); Stand: Gateway-MVP auf `develop`.
- [ ] **Passphrase sichern**, getrennt vom Backup des Datenverzeichnisses: verloren = Daten verloren.

## Offene Fragen

Die sechs Fragen zum Epic „transfer über MCP“ stehen oben mit Empfehlung. Alle anderen
Punkte sind entschieden oder stehen unter „Später“.
