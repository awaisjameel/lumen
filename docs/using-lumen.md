# Using Lumen

These examples use a folder such as `D:\Pictures\Weekend`, containing photos
you are comfortable testing. Names and queries are examples you can copy, not
special commands. Your results depend on the photos, completed indexing and
visibility settings. See [installation](../README.md#installing) first.

## Add a folder and let indexing catch up

On first run, continue through Welcome, choose a suggested folder or add your
own, review the selection and choose **Start browsing**. Later use
**Settings → Library and folders** to add or remove sources. Pick a parent
folder once: sources cannot overlap, and subfolders are included automatically.

Adding `D:\Pictures\Weekend` lets Lumen read the files in place. It does not
copy them into the library or reorganise them. Thumbnails appear before AI work
finishes. Select the activity card at the bottom of the sidebar for progress,
files that could not be read and a pause button. On battery, while the PC is
busy or behind a full-screen app, indexing may wait. Check
**Settings → Indexing and performance** if progress seems paused.

During a scan, newer days can appear above the day you are browsing.
The grid keeps your place so you can open photos as their thumbnails arrive.
Select **Jump to newest** (the up arrow beside the zoom controls) to go
straight to the top.

New files and changes are watched, and sources are checked at startup. Removing
a source does not delete its originals. Byte-identical copies normally share
one library item with several paths; large files use sampled hashes, so this is
not a forensic full-file comparison tool.

## Browse photos and play a video

Use **Library**, select a day and open a tile. Arrow keys navigate; `I` toggles
details; `Esc` closes Details first, then the viewer. The viewer offers fit and
actual size, zoom, a filmstrip, a slideshow and comparison. Rotating and
flipping change only how Lumen shows a photo, never the file.

Videos are off by default: enable them in **Settings → Library and folders**.
Use the Library's All / Photos / Videos filter. Some codecs play directly;
others are converted locally while playing. The container suffix alone does
not guarantee direct playback. Seek to another point to start a new converted
stream. Video controls include tracks, text subtitles and frame export where
available.

![A photo of a coffee cup on a wooden table open in the viewer, with its date, place and metadata in the details panel](screenshots/viewer.webp)

The viewer loads a preview first. A RAW may use an embedded preview if it cannot
be developed; a viewing copy may be resolution-limited. The label describes
what is actually available. See [known format limits](beta-testing.md#known-limits-of-this-beta).

## Search by meaning, person or text

Press `Ctrl+F` or `/`, then try these queries with suitable photos:

| Query | Expected behaviour | Limit |
| --- | --- | --- |
| `coffee cup` | Semantic matches, strongest first. | AI embeddings must exist; the first query may load a model and take longer. |
| `cat on a sofa` | Matches the scene's meaning rather than filenames alone. | Plausible matches can be wrong, and a weak query may return nothing. |
| `Ali` | A named person's visible photos. | Name them in People first; a name in a filename does not name a face. |
| `Ali and Sara at the beach` | Photos of both named people, ranked for the remaining description. | Both people must be recognised or manually assigned in the photo. |
| `me at the beach` | Photos of the person you marked **This is me**. | Choose yourself in People first; see [Me and relationships](#me-and-relationships). |
| `my mum and my friends` | Photos with your Mum and at least one of your Friends. | Relationships are only what you set; `my` is required, so `mum` alone stays a description or a name. |
| `invoice total` | Photos whose recognised text contains every word come before the semantic matches. | Turn on **Find text in screenshots and documents** in **AI and search** first. English only, and only photos the AI sorts as screenshots or documents are read. |

Suggestions in the search box help you select named people. Video search can
open the best matching moment. Hidden/blocked content follows the same visibility
rules as the Library. Search is not a guarantee that a particular object,
person or exact phrase will be recognised.

An empty search box offers recent searches saved in your library. **Clear recent
searches** forgets them; new searches are saved again. If clearing fails, Lumen
reports the failure and reloads the engine's current, privacy-filtered history
unless a newer search or reload has already taken over. If that read also fails,
the list stays empty until you reopen the box and it can read the library again.

![Search results for snowy mountains at sunrise, best matches first](screenshots/search.webp)

## Name a person and correct faces

1. Open **People**, then an unnamed person. Choose **Add a name** or click the
   name on their page. Enter `Ali` and choose **Save name**.
2. Open **Review faces** (also the **Faces** tab). The least alike faces appear
   first. Select an incorrect face and choose **Not Ali**. The photo stays in
   the Library; the AI must not put that face back into Ali's group.
   A face that looks like no one else then waits in People, first under **Who
   are these?**, for you to say who it is.
3. If you know who it is, select it and choose **Move to someone…**, then enter
   an existing name or create another person. Selecting one face also allows
   **Use as their picture**.
4. To merge two groups of the same person, choose **Merge with someone…** from
   the person's actions, or give one of them the other's name: Lumen shows the
   existing person and asks whether they are the **Same person**. Confirm only
   if they really are. Clearing a name keeps the photos grouped.

![The Faces tab of a person named Sample astronaut, with one face selected and the Not Sample astronaut, Move to someone and Use as their picture actions](screenshots/faces.webp)

New automatic groups need clear faces in at least three photos. **Photos before
someone new appears**, under **Settings › AI and search**, changes that number:
a lower one finds more people, and more strangers. People you named or corrected
always show. Small, blurred or turned-away faces can remain unassigned. Details can offer **Who is this?**
for those faces. User assignments and names take precedence over clustering.
**Hide from People…** hides the identity while leaving photos visible;
**Block this person…** can hide their photos too. Review the block mode before
confirming. See [privacy](#hide-block-and-unblock).

The person page's **Most photographed with** lists co-occurrence, not inferred
family relationships.

## Me and relationships

Lumen can know which person is you and what the others are to you, so a search
for `me` or `my mum at the beach` finds the right people. Both are optional and
private to this library; Lumen never guesses them from photos.

1. Open **People**. Until someone is Me, **Which one is you?** offers the most
   photographed people: choose yourself, or **Not now**. Any person's actions
   also offer **This is me**, and **This isn't me** takes it back.
2. Open a person and choose **Add a relationship** beside their name (also in
   their actions and on each card's menu). Type to filter, such as `gr` for
   Grandma, Grandad, Grandparent and Grandchild, and use the arrow keys and
   `Enter`, or type your own word, such as `Coach`, and choose **Use “Coach”**.
   **Remove relationship** takes it away; the name stays as it was.
3. Search for `me`, `my mum`, `my parents`, `my friends` or `my coach`.

![The page of a person named Sample astronaut, with the relationship editor open beside the name and Friend highlighted](screenshots/relationships.webp)

Rules that keep your choices safe:

- One person is Me. Choosing someone else, or choosing a person who has a
  relationship, first says what will change: Me has no relationship.
- Relationships are relative to you, not to the Me person. Removing or changing
  Me keeps every relationship.
- Several people may share a relationship. `my friends` finds any of them;
  `my friend` with two friends shows photos of either and names both, with
  **Only Sara**-style buttons to choose one. A person named `My Mum` beside
  someone set as Mum is treated the same way: Lumen never picks one for you.
- A phrase no one has yet, such as `my mum` before anyone is Mum, is searched
  as a description, and the results say **No one is set as “my mum” yet**.
- A label is up to 40 characters. A built-in word, such as `mom` or `Mummy`,
  becomes that relationship; `me` and `family` cannot be labels.
- Renaming, removing a name, splitting faces and new face recognition keep Me
  and relationships. Merging two people keeps Me and a relationship they share;
  if they disagree, Lumen asks which relationship to keep. Clustering never
  merges away a person with Me or a relationship.
- A hidden or blocked person cannot be chosen or found by `me` or `my …`. A
  search that would name only blocked people says something is blocked.

## Correct Things and make albums

Open a photo's details to add a manual tag such as `Weekend`, or remove an
incorrect Thing. A manual correction overrides AI tagging. If scheduling text
reading fails after a tag saves, the tag appears immediately and the activity
card says **Text reading will retry**. Lumen retries automatically, including
after a restart. If the notice persists, follow **Review Settings** to save a
local problem report. A failed tag save keeps your draft for another attempt.
On **Things**, a
custom label such as `red bicycle` searches the existing library immediately;
it is a semantic prompt, not a newly trained model. The confidence control in
**AI and search** changes automatic matching without rescanning files.

To collect a trip, open **Albums → New album**, name it `Weekend`, then select
photos in the Library and use **Add to album…**. A manual album stores membership
without moving files. A **Smart album** saves rules instead and follows the
library as it changes: for example, turn on **Favourites only** and set **Media**
to **Photos** for a live view of your favourite photos, or choose a **Thing**
such as Mountains. Deleting an album does not delete its originals, and
membership follows files renamed or moved through Lumen. As you edit a smart
rule, its preview shows the current matching count and up to three sample
items. If the preview cannot be read, **Try again** retries the same draft;
the previous images are cleared until a current read succeeds.

An unrelated privacy change pauses an open album draft while Lumen checks
visibility. The form returns with your unsaved fields if the album is still
available. **Try again** after a failed check only reads the current state.
A hidden or deleted album closes its editor; a hidden Thing or person requires
an explicit replacement. A preview that detects an unavailable reference also
clears its old name while checking the current choices. **Try again** reloads
those choices; choose a replacement explicitly before saving. If the saved definition changed elsewhere, your draft
stays visible but cannot overwrite it: **Reload saved version** asks before
discarding your unsaved changes and waits for the current album and choices,
or **Cancel** closes the draft.

Undo of single-photo or selection favourites, album memberships and date/place corrections
shows progress and **Cancel remaining**.
Completed changes stay in place. **View outcomes** lists results a page at a
time; **Retry failed items** retries failures, while **Resume cancelled items**
continues the remainder. A newer edit to the same photo's field or album membership
supersedes its older Undo, so later choices are kept. This includes a newer request that later
fails or is cancelled; use that action's feedback to recover it. Undo continues
when you browse elsewhere and leaves the current selection alone. Dismissing
its notice stops future work and discards its remaining recovery; these offers
are kept only for the current app session. A failed view refresh has its own
retry and never repeats completed changes.

Album Undo includes only memberships that action actually changed; memberships
already present stay in place. Deleting an album retires its pending membership
Undo. A blocked target can fail and be retried after unblocking. Date/place Undo
restores an earlier user correction when present, or returns to the underlying
metadata (including no GPS). It can reverse a correction that hid its own photo
under a place block. The details panel currently corrects one photo at a time.

A saved collection name or pin keeps its Undo offer if refreshing the screen
fails. The refresh error does not mean the edit was rolled back. Finishing a
save after you open another collection does not close that collection's draft.

![Three smart albums, By the sea, City walks and Mountain views, each following a Thing](screenshots/albums.webp)

Places need GPS or a location correction; the bundled atlas is an approximate
nearest-city grouping, not an online street map. Events group photos by time
gaps and location changes. You can rename or pin an event without changing
the source files' metadata. See [Places and Events](features.md#9-places-and-events).

An album, Thing or event names its top places in the header. Select a place
name to open its photos. These links follow location corrections and Undo
without reopening the collection. If place metadata cannot be read, **Try
again** reloads it; blocked place names stay hidden during a failed refresh.

On an event's page, **Reset name** restores its automatic title. **Undo** after
a rename restores the previous naming choice: an automatic title follows later
date or location corrections, while a custom title keeps your wording.

## Hide, block and unblock

Use a collection's actions or a photo's block action. Create a PIN when prompted.
Review whether the action hides **only the label/person** or **the photos too**.
Photo-hiding blocks remove matching media from ordinary grids, search, counts,
covers and media access. Label-only hiding leaves photos visible.

Open **Settings → Privacy and blocked**, unlock with the PIN, then review or
unblock an entry. A new block offers a brief Undo. The unlocked gate locks when
you leave or after 10 idle minutes. Wrong attempts are rate-limited. If the PIN
is forgotten, use the Windows sign-in reset offered there.

If no Things, Places or Events remain visible, **Manage blocked items** on
that screen opens the same PIN-protected manager. Unblock the collection and
return to its screen to see it again.

Blocking is an application visibility feature. It does not encrypt photos,
erase them or prevent access in Explorer or other applications. Avoid sharing
screenshots or problem reports containing names you intended to hide.

## Review duplicates and use Trash safely

Open **Duplicates** to inspect exact copies and visually similar groups. The
best-copy suggestion favours resolution and other quality signals; inspect it
yourself. Similar images can be different moments. Confirm the removal only
after choosing which copies to keep.

**Move to Trash** (`Delete`, with items selected) hides a library item and offers Undo; it does not immediately
remove the source from disk. In **Trash**, restore it or choose **Delete from
disk** and confirm to send it to the **Windows Recycle Bin**. Nothing is emptied
automatically or permanently deleted by Lumen. Do not empty Windows' Recycle
Bin until you are satisfied with your choices.

## Rename, move, export and organise files

From selected media, open **File tools**. Preview a rename or move before
applying it. Journalled moves recover after interruption and can be undone;
name collisions receive a numbered name instead of overwriting another file.
An export writes originals or converted JPEG/PNG copies to a chosen folder,
reporting each outcome. Between solid-state drives it copies several files at
once. To a USB stick or a hard disk it writes one file at a time, but still
converts several at once when the photos are on a solid-state drive. Display
rotation does not edit the original.

For a whole-library move, open **Settings → Files and organisation → Organise
files on disk…**. Try this folder scheme in the preview:

```text
{Year}/{Month}/{Event}/{Name}
```

The preview lists planned moves, skips and renamed collisions before anything
happens. Blocked, trashed and missing files are excluded. Review it with a small
test folder first. XMP sidecars are a separate, off-by-default setting: enabling
them writes `photo.jpg.xmp` beside originals. Lumen rewrites only sidecars it
created; its sidecar-removal action sends those files to the Recycle Bin.

## Analyse compression before saving copies

Select a supported JPEG/PNG, choose **Compress losslessly…**, or open
**Compression** under Tools. Pick a mode, analyse, then review measured sizes,
preservation results and skip explanations. Save selected **new copies** only
when the review is satisfactory.

| Mode | Result |
| --- | --- |
| **Optimise existing format** | Smaller JPEG or PNG copies that keep their format. |
| **Reversible JPEG to JPEG XL** | A JPEG XL copy from which Lumen can restore the original JPEG, byte for byte, into a new file. |
| **Convert losslessly to JPEG XL** | A lossless JPEG XL copy of an eligible plain RGB/RGBA PNG without extra metadata. |

More CPU threads under **Advanced options** analyse several files at once.
Between solid-state drives, Lumen saves several reviewed copies at once.
Pause/cancel and restart recovery are available. The source is not replaced;
keeping both files consumes more disk space overall. Other programs may not
open JPEG XL. Sources above 16 million pixels or 256 MiB, animations, unsupported
metadata and other ineligible inputs are skipped with a reason. History keeps
the newest 100 runs; save wanted copies before old reviews age out. Same-format
replacement and Undo are deferred.

## Common settings and help

- **Appearance:** light/dark/system, accent, density, text size and thumbnail fit.
- **Library and folders:** sources, video indexing and excluded formats.
- **AI and search:** how alike faces must be to count as one person, how clear
  a face must be and how many photos it takes to make someone new a person, tag
  confidence, how far a search goes beyond its best matches, whether the AI may
  use the graphics card, and **Find text in screenshots and documents** (off by
  default). A stricter face setting groups people again, except those you named
  or corrected.
- **Indexing and performance:** battery/busy/full-screen pauses, CPU threads,
  manual pause and indexing only while away.
- **Viewing and playback:** fit, wheel behaviour, slideshow, video controls
  and optional playback history.
- **Accessibility and shortcuts:** reduced motion, focus and shortcut changes.
  `Ctrl+K` opens the command palette; `?` opens the shortcut reference.
- **Backup and presets:** preview a customisation file before applying it.
  These files carry interface preferences, not a backup of photos, names or
  albums. Folders, PIN, blocks and history are excluded.
- **Updates and about:** version, licences, local logs and problem reports.
  Public update delivery remains disabled; see [release status](release-status.md).

Settings are saved in the library database. A section's Reset and Reset all
offer confirmation; review what the dialog includes. For a problem, follow
[the problem-report instructions](beta-testing.md#sending-a-problem-report)
and inspect the ZIP for private paths before sharing it.
