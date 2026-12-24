A web-based photo viewing and indexing application.

Written in go with minimal dependencies and htmx front-end with SQLite for data storage.

Dockerized

See [Architecture and Roadmap](docs/ARCHITECTURE.md) for the data model, indexing
behavior, UI routes, testing, and planned enhancements. Run `npm install` followed by
`npx playwright install chromium` once to enable the browser test.

## Run

Point `PHOTO_ROOT` at an existing photo library, then start the stack:

```sh
PHOTO_ROOT=/absolute/path/to/photos docker compose up --build
```

Without Docker, run `fast-fotos [-name NAME] [PHOTO_DIR]`. `PHOTO_DIR` is used when
`PHOTO_ROOT` is not set, and the database defaults to `fast-fotos.db` in the current
directory (override with `DATABASE_PATH`). `-name` (or `INSTANCE_NAME`), for example
`-name "John's"`, is shown after the application name in the top bar and in the DLNA
device name.

Open http://localhost:8080 and choose **Index photos** or **Reindex all**. The source directory is mounted
read-only. Files retain their directory structure; Fast Fotos stores relative paths,
extracted capture time/GPS coordinates, and JPEG thumbnails in SQLite (640px maximum
dimension by default).
Indexing continues in the background if you refresh or navigate away; its progress and a stop control remain
available in the header.

Indexing uses a bounded worker pool. Set `INDEX_WORKER` to control concurrency and
`RESIZE_FILTER` to choose `bilinear` (default), `approx-bilinear`, or `catmull-rom`
thumbnail resizing. `THUMBNAIL_MAX_DIMENSION` controls the maximum thumbnail side
(default `640`).
Set `LOG_LEVEL` to `debug`, `info` (default), `warn`, or `error` to control application
log verbosity. Application logs are written to stdout.
At `debug` level, SQL statements are logged with their source function and line,
without their bound parameter values. Pages also show a collapsible template
variables panel, which may expose photo metadata and filesystem paths to visitors.
`make dev` runs the application with debug logging enabled.

Compose installs the default offline reverse-geocoding provider automatically on
startup when the data is missing:

The container downloads the official GeoNames files (`cities500.zip`,
`admin1CodesASCII.txt`, `admin2Codes.txt`, and `countryInfo.txt`) into a persistent Docker volume,
which Compose mounts automatically. Startup is idempotent; existing files are
retained. The
`GEONAMES_AUTO_INSTALL` setting can be set to `false` to disable downloading. To use
another directory, set the Compose `GEONAMES_DIR` variable to that host directory
(the directory must be writable by the container user).
The files are loaded at startup and
locations are stored with indexed photos. GeoNames data requires attribution under
CC BY 4.0; see `docs/ARCHITECTURE.md`.

Locations normally display as `settlement, region, country`. When the
nearest settlement is more than 5 km away, Fast Fotos displays the smallest available
administrative area and country instead. This avoids assigning a remote rural or island
photo to a distant town.

The standalone `./scripts/install-geonames.sh` command remains available for
installations outside Docker.

## Searching photos

The **Search** view can filter photos by capture date range, detected object label,
camera model, focal-length range, whether the flash fired, settlement, region, and
image-quality bands: sharpness (Laplacian variance), exposure and contrast
(histogram), and overall quality (BRISQUE). Quality scores are computed in the
background after indexing, so new photos become searchable by them shortly after.
Results use the same selection controls as the timeline and galleries, so they can
be downloaded or added to a gallery. Existing photos need **Reindex all** after
upgrading to populate the camera, focal-length, and flash fields.
Selections are stored in the reserved selected gallery at `/selected` (gallery ID
`0`) in SQLite, so they remain available across views and application restarts.
Use **Clear selection** to remove them.

Indexing hashes supported files to detect unambiguous moves and retain gallery
memberships. Identical copies are kept separate; ambiguous matches remain
unavailable in galleries rather than being guessed. A missing file restored to
its original path becomes available again on indexing. If a file is both moved
and edited between scans, it cannot be matched automatically.

Existing libraries need one successful index after upgrading to establish hashes
before moves can be detected. The first hash scan reads every supported file and
can take significant time for large libraries and videos. Completed hashes are
cached even if indexing is stopped; later scans reuse them when file size and
modification time are unchanged. Changes that preserve both may not be detected.

Each image has a dedicated `/image/<id>` page. It shows metadata in the left panel
and the full image in the main panel. Image links retain their source collection, so
Escape returns to it and Page Up/Page Down navigate to the previous or next photo.
When an associated raw file is present beside the image, the image page shows a
**Download raw** link.

Photo and gallery pages also offer a processed download: JPEG and PNG images receive
mild automatic exposure correction, sharpening and a subtle vignette. Raw files
and sidecars remain unchanged. Other formats, or images that cannot be processed,
are included unchanged. JPEGs are re-encoded and PNGs are converted to 8-bit;
PNG metadata is not retained. Successfully processed filenames have a `-processed`
suffix. The source files are never modified. Downloads containing just one file
are sent directly; multiple files are packaged as a ZIP.
Processing is limited to images of at most 120 megapixels and files of at most
128 MiB; larger files are included unchanged. Large images can require substantial
memory and processing time.

The Compose image also provisions ONNX Runtime 1.29.0 and the offline object-detection runtime and
YOLOv11 Small model into the persistent `fast-fotos-models` volume. Set
`OBJECT_AUTO_INSTALL=false` to disable this download; `OBJECT_MODEL_DIR` controls
the model directory. Detection is separate from indexing: in the background, and only
while indexing is idle, the detector runs against the thumbnail of every photo not yet
processed (it is interrupted whenever indexing starts and resumes afterwards) and stores distinct high-confidence COCO labels such as `Person` and
`Bicycle` with the photo.

### Optional YOLO-World detector

YOLO-World uses an editable list of categories instead of the fixed COCO
vocabulary. It is experimental: it can miss objects or produce incorrect tags,
and is not necessarily more accurate than YOLO11. It processes existing
thumbnails, so small objects can be missed. The supplied YOLO-World weights are
[AGPL-3.0](https://huggingface.co/Instemic/yolo-world-onnx); the CLIP text
encoder comes from [Xenova/clip-vit-base-patch32](https://huggingface.co/Xenova/clip-vit-base-patch32).
The download is approximately 440 MB.

Install into a writable host directory for `make dev`:

```sh
sh scripts/install-yolo-world.sh ./yolo-world-model
OBJECT_MODEL_DIR=./fast-fotos-models \
YOLO_WORLD_MODEL_DIR=./yolo-world-model make dev
```

Compose automatically downloads YOLO-World on first startup into
`./fast-fotos-models` by default, without selecting it. To use a different
host directory, set `YOLO_WORLD_HOST_DIR` in your Compose `.env` file:

```dotenv
YOLO_WORLD_HOST_DIR=./yolo-world-model
```

For custom Docker configurations that set only `OBJECT_MODEL_DIR`, YOLO-World
defaults to its `yolo-world` subdirectory. `YOLO_WORLD_MODEL_DIR` overrides it.
Run `docker compose up -d --build` after changing it. Set
`YOLO_WORLD_AUTO_INSTALL=false` in `.env` to disable the download and provide
the files yourself. Compose needs write access to the directory when automatic
installation is enabled; preinstalled files must be readable by the container
user. An optional model download failure is logged and does not stop the app.

On the **Maintenance** page, select a model and choose **Apply model**. YOLO11
Small is the default. The selection is saved in the database and survives
restarts. Changing it clears all existing object labels and queues all available
photos for detection again; indexing must be idle when changing models. The
new model must load successfully before the selection or labels are changed.
`OBJECT_DETECTOR=yolo11|yolo-world` sets the initial choice only when no model
has been saved on the maintenance page. `YOLO_WORLD_MODEL_DIR` defaults to
`./yolo-world-model` outside Compose; Compose uses `YOLO_WORLD_HOST_DIR` for
the host directory.

Edit `categories.txt` in the YOLO-World model directory (one English category per line; at most
256) and restart the app to change the vocabulary. Startup can take longer while
the text model prepares the categories. Changing a model's files or vocabulary
causes background detection to run again; in that case, existing labels remain
visible until each photo is successfully processed. A full photo reindex is not
required. Re-indexing a photo clears its old object labels immediately;
background detection adds fresh labels afterwards.

### Optional face detection

Face detection is off by default. It runs locally in the background while
indexing is idle, using the existing ONNX Runtime. It detects faces and groups
similar faces into people; results are approximate, so review and correct them
before relying on a match. Pending object detection runs first, and the initial
face scan may take considerable time. Recognition does not identify a person's name:
assign names yourself on the Faces page.

For `make dev`, install the separate YuNet and SFace models:

```sh
sh scripts/install-face-models.sh ./face-models
```

For `make dev`, set `OBJECT_MODEL_DIR=./fast-fotos-models` to the directory
containing ONNX Runtime, and optionally set `FACE_MODEL_DIR` (default
`./face-models`). Compose automatically downloads these models into
`./face-models` on first startup; set `FACE_MODEL_HOST_DIR` in `.env` to
choose another host directory, or `FACE_AUTO_INSTALL=false` to provide the
models yourself. Automatic installation needs a writable directory; preinstalled
files must be readable by the container user. Failed optional downloads are
logged without stopping the app. For custom Docker configurations that set only
`OBJECT_MODEL_DIR`, face models default to its `faces` subdirectory;
`FACE_MODEL_DIR` overrides it. Then enable face detection in **Maintenance**.
The Faces page shows the most recent available face for each person. Choose a
person to browse their photo collection, name them, merge groups, move individual
faces or remove false detections. Small, obscured or rotated faces can be missed
or misidentified. Original images are used up to 60 megapixels and 128 MiB;
otherwise the stored thumbnail is used when available.

Face crops, names and biometric embeddings are stored in the application
database, included in its backups, and are not sent to an external service.
Protect access to the application and its database accordingly. Disabling face
detection retains existing face data; **Disable and clear face data** removes
the records without affecting photos or galleries. It does not erase backups or
guarantee secure erasure from SQLite files. Identical images retain their
face assignments across reindexing and moves; changed images are reanalysed and
uncertain identities may need review.

After enabling GeoNames for an existing database, run **Reindex all** once so
previously indexed photos are processed and receive their locations.

**Events** groups photos by capture time and measured GPS location after indexing
and on startup. A group needs at least five photos, stays within 15 km of the previous GPS location
(or 100 km within the same region, e.g. an island group) and splits after a 48-hour gap or 14 days. Photos from the most common
settlement (assumed to be home) are excluded. Photos without
reliable GPS join only when their capture time falls inside an unambiguous group.
Names use the predominant town, region or country when available. You can copy an event
into a new gallery, or hide an event and restore it from the hidden-events list. Grouping is heuristic:
long trips may be split and ordinary photos may be grouped together.

The timeline groups photos by capture month, the map page shows clustered geotagged
photos on OpenStreetMap, and
custom galleries keep pointers to selected images without moving them from the source
library. Selected images can be downloaded as a ZIP with or without associated raw
files; both options include adjacent `.xmp` and `.json` sidecars.

During indexing, Fast Fotos uses an embedded EXIF JPEG thumbnail when one is present
and valid. Images without an embedded thumbnail continue to use a generated,
400-pixel JPEG thumbnail.

Keep your photos in their existing directory structure.

Scales to millions of photos.
Displays your photos
- month/year
- location (on a vmap)

View as thumbnails, lists, full screen
 
Featurese
- view photo metadata
- select one or more images
- download selection with or without associated raw files, including same-basename sidecar files

Running tests

go test -v ./...
npm run test:e2e

Test photo credits

The browser tests use the 20 photographs in `test-photos/`, which are the 20-photo test
corpus from [Image Load Lab](https://imageloadlab.com/image-credits) (downloaded from
Wikimedia Commons on 29 September 2026). All are published under the
[CC0 1.0](https://creativecommons.org/publicdomain/zero/1.0/) public-domain dedication,
except `snow.jpg`, which is a public-domain work. No credit is legally required; the
authors and sources are listed so the files can be checked and downloaded again. File
metadata (such as capture dates) may differ from the originals.

| File | Title on Wikimedia Commons | Author | Licence |
|---|---|---|---|
| `landscape.jpg` | [Lake Mountain Landscape](https://commons.wikimedia.org/wiki/File:Lake_Mountain_Landscape.jpg) | Bonnie Moreland | CC0 |
| `forest.jpg` | [Berk Birch (titel op object) … RP-P-1989-97](https://commons.wikimedia.org/wiki/File:Berk_Birch_\(titel_op_object\)_Verschillende_soorten_bomen_\(serietitel\)_Delineations_of_the_General_Character,_Ramifications_and_Foliage_of_Forest_Trees_\(serietitel\),_RP-P-1989-97.jpg) | Rijksmuseum | CC0 |
| `city-night.jpg` | [Price Building illuminated at night in Quebec City](https://commons.wikimedia.org/wiki/File:Price_Building_illuminated_at_night_in_Quebec_City.jpg) | Wilfredor | CC0 |
| `architecture.jpg` | [Cube berlin](https://commons.wikimedia.org/wiki/File:Cube_berlin.jpg) | Shisma | CC0 |
| `food.jpg` | [Piece of chocolate cake on a white plate decorated with chocolate sauce](https://commons.wikimedia.org/wiki/File:Piece_of_chocolate_cake_on_a_white_plate_decorated_with_chocolate_sauce.jpg) | Daria Yakovleva (minor edits by Subsidiary account) | CC0 |
| `flower.jpg` | [Macro flower wallpaper](https://commons.wikimedia.org/wiki/File:Macro_flower_wallpaper.jpg) | Free Nature Stock | CC0 |
| `animal-fur.jpg` | [Secondhand vintage fur coats and shawls in Prague shop](https://commons.wikimedia.org/wiki/File:Secondhand_vintage_fur_coats_and_shawls_in_Prague_shop.jpg) | MAKY.OREL | CC0 |
| `bird.jpg` | [Speculum Feather from Pacific Black Duck](https://commons.wikimedia.org/wiki/File:Speculum_Feather_from_Pacific_Black_Duck.jpg) | Hallo3800 | CC0 |
| `beach-sky.jpg` | [Sunset sea and sky (Unsplash)](https://commons.wikimedia.org/wiki/File:Sunset_sea_and_sky_\(Unsplash\).jpg) | James Harris jharris | CC0 |
| `street-sign.jpg` | [Street sign in San Ramón, Costa Rica](https://commons.wikimedia.org/wiki/File:Street_sign_in_San_Ram%C3%B3n,_Costa_Rica.jpg) | Bernard Gagnon | CC0 |
| `market.jpg` | [Sang Farsh Fruit and Vegetable Market](https://commons.wikimedia.org/wiki/File:Sang_Farsh_Fruit_and_Vegetable_Market.jpg) | Behnam9395 | CC0 |
| `interior.jpg` | [Living room of a typical rural house in northeast Brazil](https://commons.wikimedia.org/wiki/File:Living_room_of_a_typical_rural_house_in_northeast_Brazil.jpg) | Wilfredor | CC0 |
| `car.jpg` | [Google Street View camera car in Barcelona](https://commons.wikimedia.org/wiki/File:Google_Street_View_camera_car_in_Barcelona.jpg) | Jove | CC0 |
| `snow.jpg` | [Winter (The Vicarage Garden under Snow) – Van Gogh](https://commons.wikimedia.org/wiki/File:Winter_\(The_Vicarage_Garden_under_Snow\)_-_Van_Gogh.jpg) | Vincent van Gogh | Public domain |
| `sunset.jpg` | [Sunset Key and Sailboats, Florida, 2025](https://commons.wikimedia.org/wiki/File:Sunset_Key_and_Sailboats,_Florida,_2025.jpg) | Julian Lupyan | CC0 |
| `texture-rock.jpg` | [Grey speckled patchy granite rock seamless stone surface texture](https://commons.wikimedia.org/wiki/File:Grey_speckled_patchy_granite_rock_seamless_stone_surface_texture.jpg) | Sisters.seamless | CC0 |
| `waterfall.jpg` | [Cascade de Glandieu, octobre 2019 (1)](https://commons.wikimedia.org/wiki/File:Cascade_de_Glandieu,_octobre_2019_\(1\).jpg) | Benoît Prieur | CC0 |
| `coffee.jpg` | [Cup of coffee in Café Butter – Prenzlauer Berg, Berlin](https://commons.wikimedia.org/wiki/File:Cup_of_coffee_in_Caf%C3%A9_Butter_-_Prenzlauer_Berg,_Berlin.jpg) | Edward | CC0 |
| `bicycle.jpg` | [Bike on a snowy street in Quebec City at night](https://commons.wikimedia.org/wiki/File:Bike_on_a_snowy_street_in_Quebec_City_at_night.jpg) | Wilfredor | CC0 |
| `desert.jpg` | [Sossusvlei Dunes Namib](https://commons.wikimedia.org/wiki/File:Sossusvlei_Dunes_Namib.jpg) | Vicartb | CC0 |

TODO
- saved as new collection
-- create collection called 'saved items' with id = 0. this cannot be deleted
-- gallery template should get the saved value and set the checkbox to this value. can this be done in collect photos?
-- changing the checkbox should add/remove to collection id 1
-- unselect all should be 'remove from saved items' and remove all in gallery to collection id 1 (if we're viewing collection id 1 then we should refresh)
-- select all should be 'add to saved items' and add all in gallery to collection id 1 (but don't display this for collection id 1)
-- then you can save a bunch of items and then add them to another collection!

- Beef up tests - take screenshot on failed tests
* Camera name
- Export collection to csv
* remove photo from current collection
- remove selection on individual page (and move options to left-side?)
- keyboard shortcuts for everything
- better way of identifying video
- upload selection to...
- move to collectphotosbyid 
* make search fields smaller
- new search criteria - media type, video length, orientation, min height or width
- create 'default' 'selected' collection - cannot be deleted.
- hide/unhide left panel
- better thumbnails option
- geocode option
- logging some things (eg indexing) to a db table which can be purged and viewed
