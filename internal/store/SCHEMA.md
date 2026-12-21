`inventory.schema.json` is a copy of the GLPI inventory format schema:

- Project: https://github.com/glpi-project/inventory_format (MIT license, Copyright (c) 2020-2025 Teclib' and contributors)
- Version: glpi-project/inventory_format 1.2.6 (schema `"version": "1.0"`)
- Copied from: GLPI's `vendor/glpi-project/inventory_format/inventory.schema.json`

The store creates one SQLite table per section of `content`, with one column
per property. Update the copy when the format changes.
