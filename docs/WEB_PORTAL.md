# Read-only web file portal

The v-sftp daemon includes an authenticated browser portal at /portal/. It provides users with a responsive file browser and file downloads while preserving the same per-user storage boundary as SFTP.

## Scope

The portal is deliberately read-only. It supports:

- Password-based sign-in for enabled accounts.
- Browsing directories and viewing file names, types, sizes and modification times.
- Inspecting extracted file metadata in a file-details panel, grouped by the metadata library's namespaces.
- Searching and sorting the current directory.
- Browsing a responsive photo gallery for images in the currently open directory, with lazy-loaded thumbnails.
- Opening an immersive preview with directional slide/fade transitions between images, previous/next controls, and a gallery position indicator.
- Navigating the viewer with left/right arrow keys and closing it with Escape; keyboard focus remains within the modal and returns to the invoking control when it closes.
- Using touch-swipe navigation on touch-enabled devices.
- Viewing image dimensions alongside file size, format, modification time, and selected extracted metadata in a contextual information panel.
- Inspecting complete extracted metadata in the dedicated metadata explorer.
- Previewing allowlisted raster images, PDF documents, and plain-text formats inline, with loading and preview-failure states.
- Downloading individual files.
- Managing multiple SSH public keys on the signed-in account, including fingerprint display and individual revocation.
- Signing out and expiring server-side sessions.

The file workspace remains read-only: it does not support uploads, file or directory creation, renaming, moving, deletion, metadata changes, or sharing. The account owner can add and revoke their own SSH public keys from the account-security section.

## Authentication and permissions

Portal sign-in uses the existing bcrypt password hash associated with the SFTP account. Disabled accounts and accounts without a password cannot sign in. SSH public-key authentication is not a browser-login mechanism. Signed-in users can manage up to 20 SSH public keys for SFTP authentication. Keys are stored as newline-delimited OpenSSH authorized-key entries; the portal displays SHA256 fingerprints and permits revocation of individual keys. Only one plain public-key line is accepted per submission; authorized_keys options are rejected. Key changes affect subsequent SSH authentication attempts and do not disconnect existing sessions.

The account must have the List permission to enter the portal and browse directories. The Read permission is checked independently for every download. A user with List but without Read can browse metadata but cannot download file contents. All paths are resolved within the authenticated user's filesystem root or database user ID; a request cannot select another account's storage.

Sessions use random 256-bit bearer tokens in HttpOnly, SameSite=Strict cookies, with a 12-hour expiry. A separate random CSRF token is required for the logout POST. Sessions are held in daemon memory and are invalidated by logout, expiry, account disablement, or daemon restart. Authentication attempts are rate-limited.

The daemon sends restrictive browser security headers, including a same-origin Content Security Policy, frame denial, and nosniff. Portal HTML and assets are embedded in the daemon binary.

## Listener and deployment

Self-registration is optional and disabled by default. Set `WEB_SIGNUP_ENABLED=true` and restart the daemon to expose the account-creation form on the login page and landing page. New accounts use password authentication, receive a private user root, and start with read, list and write permissions (no delete permission); the browser portal itself remains read-only. Registration is rate-limited to three attempts per source address and username per minute. Usernames follow the same safe 1–64 character rule as administrator-created accounts; passwords must be 12–72 bytes. There is no email verification or approval workflow, so enable public registration only when that is acceptable for your deployment. Put the portal behind HTTPS before exposing it beyond localhost. Set `WEB_SIGNUP_ENABLED=false` (or omit it) to disable new registrations; existing accounts are unaffected.

The portal listener is configured independently from SFTP and health checks:

| Variable | Default | Purpose |
|---|---|---|
| WEB_ADDR | 127.0.0.1:8082 | HTTP listener address |
| WEB_COOKIE_SECURE | true | Mark the session cookie Secure |
| WEB_SIGNUP_ENABLED | false | Allow public self-service account registration |

The default listener is loopback-only. To make the portal remotely available, place it behind a TLS-terminating reverse proxy and configure WEB_ADDR to bind to an appropriate private interface. Do not expose the portal over untrusted plaintext HTTP. Keep WEB_COOKIE_SECURE=true when HTTPS is used. Set it to false only for local, non-production HTTP development.

The reverse proxy should preserve the original Host header, forward requests to the configured listener, enforce its own request and connection limits, and avoid caching authenticated responses. The application sets Cache-Control: no-store on API responses and the portal document.

## HTTP endpoints

| Method | Path | Purpose |
|---|---|---|
| GET | /portal/ | Portal application |
| GET | /portal/api/config | Return non-secret portal feature configuration |
| POST | /portal/api/login | Authenticate with username and password |
| POST | /portal/api/signup | Create an account when `WEB_SIGNUP_ENABLED=true`; returns a signed-in session |
| GET | /portal/api/ssh-keys | List the signed-in account's SSH key fingerprints and comments |
| POST | /portal/api/ssh-keys | Add one SSH public key; requires X-CSRF-Token |
| DELETE | /portal/api/ssh-keys | Revoke one key by fingerprint; requires X-CSRF-Token |
| POST | /portal/api/logout | Invalidate the current session; requires X-CSRF-Token |
| GET | /portal/api/me | Return the current account identity and CSRF token |
| GET | /portal/api/files?path=... | List one directory |
| GET | /portal/api/metadata?path=... | Extract metadata for one file (requires List permission; extraction is on demand) |
| GET | /portal/api/download?path=... | Download one file |\n| GET | /portal/api/preview?path=... | Inline preview of allowlisted formats |

The API returns JSON errors with an error code. Directory paths are virtual-root-relative and traversal components are rejected. Temporary upload paths are not exposed.

## Storage behaviour

Filesystem storage is opened through the existing confined os.Root mechanism. Database storage queries rows and content chunks using the authenticated user's database ID. Portal directory listing, previews, and downloads do not create directories, update file access timestamps, or write file content. Preview responses use the same confined storage boundary and require Read permission. Download responses stream through bounded range readers for the database backend rather than loading an entire file into memory.

## Limitations

- Sessions are in-memory and do not survive a daemon restart.
- Browser login requires a password credential; SSH-key-only accounts need a password set by an administrator before portal access. Self-registration creates password-based accounts when enabled.
- Metadata extraction uses [go-metadata](https://github.com/mutablelogic/go-metadata) and is performed on demand from the original file. It supports metadata handlers for images, PDF and Office/OpenDocument files, ebooks, archives, text and source formats, email, audio and video. The standalone builds use CGO_ENABLED=0 to preserve portable binaries and avoid bundling native-library licensing obligations; consequently audio/video stream metadata, full EXIF, HEIF/AVIF and camera RAW extraction require a future native-enabled build. Extraction is limited to 512 MiB per file, 30 seconds, 256 returned fields, and 4 KiB per field. Metadata is never written back to or embedded in the source file.
- Preview support is limited to raster images (JPEG, PNG, GIF, WebP, AVIF), PDF, and plain-text formats (TXT, Markdown, CSV, logs, JSON, XML). SVG, HTML, scripts, archives, and unknown formats are not rendered inline. The gallery covers the currently open folder, not a recursive index. Image transitions respect the browser's reduced-motion preference. Preview loading and metadata extraction are independent: a file can be previewed even when metadata extraction returns no fields or a note. Image transitions respect the browser's reduced-motion preference. Preview loading and metadata extraction are independent: a file can be previewed even when metadata extraction returns no fields or a note.
- Storage quotas and aggregate usage reporting are not currently exposed.
