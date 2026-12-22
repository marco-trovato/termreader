# Vendored libmobi

This directory contains the Debian `libmobi-dev` / `libmobi0t64` packages
(version 0.12+dfsg-1) unpacked into `root/`:

- `root/usr/include/mobi.h`
- `root/usr/lib/x86_64-linux-gnu/libmobi.a`
- `root/usr/share/doc/libmobi*/copyright`

libmobi is Copyright (c) Bartek Fabiszewski and licensed under **LGPL-3+**.
The full license text is in `root/usr/share/doc/libmobi0t64/copyright`.

It is statically linked by `huffcdic.go` via cgo; no runtime library install
is needed. The .deb archives themselves are not kept, only the unpacked files
required for building.
