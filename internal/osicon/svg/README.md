# Vendor logos

Unchanged copies from [Simple Icons](https://simpleicons.org) 16.41.0, which is
released under [CC0 1.0](https://creativecommons.org/publicdomain/zero/1.0/).
The files are named after the vendors in `internal/osinfo`.

The logos are trademarks of their owners. go-ssh only uses them to show which
system a server runs; it is not affiliated with or endorsed by any of them.

Oracle and Amazon are missing on purpose: Simple Icons removed their logos for
lack of permission. Servers running their systems show the Linux penguin.

To add or change a logo, put its SVG (a single plain `<path>`) here and run:

```bash
cd internal/osicon && go generate
```
