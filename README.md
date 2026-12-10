# HolyArrs alass plugin

Automatically align subtitles HolyArrs saves to their video with [alass](https://github.com/kaegi/alass).

The plugin subscribes to `library.subtitle`. When HolyArrs saves or upgrades a subtitle it asks a small sidecar for the constant timing offset, then applies it through HolyArrs' own `POST /api/v1/subtitles/{id}/sync` route. The fix is recorded by HolyArrs and can be undone from the subtitle's page.

Only a constant shift is applied (`alass --no-split`). Offsets below the configured minimum (100 ms by default) or above the configured maximum (60 s by default) are ignored. The sidecar reads SRT, VTT, ASS and SSA cues and finds the video as the file whose name the subtitle starts with, so `.pt-br`, `.en.sdh` and other suffixes all work.

## Parts

- `plugin/` — the signed HolyArrs plugin (pure Go, no cgo).
- `sidecar/` — an HTTP service that finds the subtitle and video in mounted media folders, runs alass and returns the offset.
- `Dockerfile` — multi-arch sidecar image (amd64, arm64).
- `.github/workflows/image.yml` — publishes the image to `ghcr.io/tommasoamici/alass-sidecar`.

## 1. Run the sidecar

```sh
docker run -d \
  --name alass-sidecar \
  -p 8191:8191 \
  -v /path/to/movies:/media/movies:ro \
  -v /path/to/tv:/media/tv:ro \
  -e ALASS_MEDIA_ROOTS=/media/movies,/media/tv \
  --restart unless-stopped \
  ghcr.io/tommasoamici/alass-sidecar:latest
```

`ALASS_MEDIA_ROOTS` is a comma-separated list of folders to search for the subtitle by its file name. The matching video must sit beside the subtitle. Optional settings: `ALASS_BIN` (default `alass-cli`), `ALASS_TIMEOUT` (default `30m`), `ALASS_ADDR` (default `:8191`).

Check it with `curl http://<host>:8191/health` → `{"ok":true}`.

## 2. Install the plugin

Until the plugin is listed in [HolyArrs-Plugins](https://github.com/HolyArrs/HolyArrs-Plugins), use **developer mode** in HolyArrs with a local build:

```sh
cd plugin
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o plugin .   # use your server's architecture
```

Copy the binary and `holyarrs-plugin.json` into the developer plugin folder on the HolyArrs server, then start the plugin in **System > Plugins**.

Once listed, install **alass Subtitle Sync** normally and approve:

- the `library.subtitle` event,
- `library.read`, `files.subtitles.read` and `files.subtitles.change`,
- the sidecar as **your own server** under *Also allow your own server* (for example `alass-sidecar.home.arpa:8191`).

In the plugin settings set **alass sidecar address** to the same hostname, e.g. `http://alass-sidecar.home.arpa:8191`. Add **Largest shift to apply (ms)** (default 60000) and, optionally, **Only sync below this score** (0 = off).

## 3. How a sync flows

1. A subtitle is saved → event `library.subtitle` with the title, `file_id`, `language` and file name.
2. The plugin finds the saved subtitle row through `GET /api/v1/titles/{id}/subtitles`.
3. `POST /v1/align` on the sidecar → `{"offset_ms": <signed ms>}`.
4. `POST /api/v1/subtitles/{id}/sync` with that offset.

The sidecar never edits media or subtitle files; HolyArrs keeps the original in its holding folder for **Undo sync**.

## Building the image yourself

```sh
docker build -f Dockerfile -t alass-sidecar .
```

## Publishing to HolyArrs users

The plugin source is here; to make it installable by everyone, open a PR to `HolyArrs/HolyArrs-Plugins` adding `catalog/holyarrs-alass.json` (a starting point is in `catalog/` here). HolyArrs reviews, builds all supported architectures, signs and hosts the plugin. Until then developer mode is the way to run it.

## Licence

AGPL-3.0 — see [LICENSE](LICENSE). alass is by kaegi and licensed separately.
