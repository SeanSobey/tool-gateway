# Discovery test listings

Made by hand for `internal/discover` tests, from the listings captured from
`sf` 2.126.4 and `twg` 1.4.6 that live in `packs/sf/listing/` and
`packs/twg/listing/`. They stand for an invented later version of each CLI:

- `sf-2.130.0-commands.json`: `data query` loses `--all-rows`, gains `--bulk`,
  `--result-format` gains `csv-bom` and `--use-tooling-api` becomes a value
  flag; `sobject describe --sobject` changes its short name; `apex list log`
  is removed; `data export tree` is added.
- `twg-1.5.0-help-map.json` and `twg-1.5.0-describe/`: `jira workitem search`
  becomes a write, `jira workitem summarize` is added, `confluence search
  text` is removed, the global `--profile` is added, `jira workitem query`
  loses `--last` and gains `--order-by`, and `confluence content list
  --status` gains `draft`.

None of these versions exist; nothing here was produced by running a CLI.
