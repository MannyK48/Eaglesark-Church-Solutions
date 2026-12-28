# Eaglsark Church

Church accounting for several assemblies, branches or parishes. A single Go program that serves a browser interface on the computer it runs on. No external libraries, no internet connection needed.

## Features

- Tithes and offerings register by member, with giving statements
- Restricted and general funds
- Vouchers, contra entries, cash book and bank reconciliation
- Income and expenditure, balance sheet, two-year comparative balance sheet and cash flow analysis
- Logins limited by role and assembly

## Run

Needs Go 1.25 or later.

```sh
go run .
```

The first run asks for the church, its assemblies and an administrator.

## Build

```sh
go build -o dist/EaglsarkChurch .
GOOS=windows GOARCH=amd64 go build -o dist/EaglsarkChurch.exe .
GOOS=darwin  GOARCH=arm64 go build -o dist/EaglsarkChurch-AppleSilicon .
GOOS=darwin  GOARCH=amd64 go build -o dist/EaglsarkChurch-Intel .
```

On Windows PowerShell, set the target first, for example `$env:GOOS="darwin"; $env:GOARCH="arm64"`.

## Layout

| Path | Contents |
| --- | --- |
| `main.go` | Server, sign-in, permissions, vouchers |
| `store.go` | Data file, tables and backups |
| `setup.go` | First-run setup and chart of accounts |
| `funds.go` | Fund balances and restricted-fund checks |
| `contra.go` | Cash and bank contra entries |
| `web/` | Browser interface (plain JavaScript) |

## Data and security

Data is kept in an unencrypted JSON file: `EaglsarkChurchData` next to the program on Windows, `~/Library/Application Support/EaglsarkChurch` on a Mac. Never commit it. The program listens only on `127.0.0.1` and is not designed to be exposed to a network.
