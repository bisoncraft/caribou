# Release Checklist

Releases are cut from a release branch. `master` carries the next version
with a `-pre` suffix. When a minor version is ready to stabilize, a
`release-vX.Y` branch is forked from `master`, and every `vX.Y.Z[-rcN]` tag
for that minor version is made on the branch. Fixes land on `master` first
and are cherry-picked to the branch. The release branch is never merged back
into `master`, because it carries the built web bundle that `master`
ignores.

Desktop installers, command-line archives and the Android app are built,
signed and packaged from a Linux host by the scripts in `release/`, and the
iOS app from a Mac; see [release/README.md](../release/README.md) for the
tooling, credentials and per-platform notes.

## 1. Before forking the release branch

Everything in this section lands on `master`, so the release branch and
every later release inherit it.

### Endpoint lists

Built-in endpoint lists decay between releases. Drop dead or degraded
entries, re-rank, add replacements, and update the verification dates in the
list comments. Assets commented out of `wallet/asset/importall/` do not ship,
so their lists can wait until they are registered again.

RPC providers for account-based assets:

| Asset | List | Check |
| --- | --- | --- |
| ETH | `defaultProviders` in `newWallet`, `wallet/asset/eth/eth.go` | `TestFreeServers`, tag `rpclive` |
| Polygon | `defaultProviders` in `Driver.Open`, `wallet/asset/polygon/polygon.go` | `TestFreeServers`, tag `rpclive` |
| Base | `defaultProviders` in `Driver.Open`, `wallet/asset/base/base.go` | `TestFreeServers`, tag `rpclive` |
| BNB | `defaultProviders` in `Driver.Open`, `wallet/asset/bnb/bnb.go` | manual (`eth_chainId`, `eth_blockNumber`) |
| HyperEVM | `defaultProviders` in `Driver.Open`, `wallet/asset/hyperevm/hyperevm.go` | manual (`eth_chainId`, `eth_blockNumber`) |
| Hyperliquid | `DefaultAPIEndpoints`, `DefaultWSEndpoints` in `wallet/asset/hyperliquid/params.go` | manual |
| NEAR | `DefaultRPCEndpoints` in `wallet/asset/near/params.go` | manual (`status`, `block`, `query`) |
| SOL | `DefaultRPCEndpoints`, `DefaultWSEndpoints` in `wallet/asset/sol/params.go` | manual (`getHealth`) |
| XRP | `DefaultRPCEndpoints`, `DefaultWSEndpoints` in `wallet/asset/xrp/params.go` | manual (`server_info`) |
| XMR | `defaultMainnetDaemon` in `wallet/asset/xmr/xmr.go` | manual (`get_info`) |

The `TestFreeServers` tests probe the list in their own test file, not the
default list, so copy the default list into the test before running it:

```bash
go test -tags rpclive -run TestFreeServers -v ./wallet/asset/eth/ ./wallet/asset/polygon/ ./wallet/asset/base/
```

Mobile builds use only the first two EVM providers (`maxMobileProviders` in
`wallet/asset/eth/providers_mobile.go`), so the top two entries of each EVM
list need to be the most reliable.

UTXO assets:

- [ ] Electrum servers: `btcMainnetElectrumServers`,
      `ltcMainnetElectrumServers` and `dashMainnetElectrumServers` in
      `wallet/utxowallet/assets/`.
- [ ] Fee-rate sources:
      `go test -tags live -run TestLiveFeeSources ./wallet/asset/btc/`.
- [ ] Zcash light-client servers: `publicMainnetServers` and
      `publicTestnetServers` in `wallet/asset/zec/zeclib/servers.go`. The
      test makes every call the wallet makes against each listed server and
      compares their chain tips and consensus branches. The comment above
      the lists says what qualifies a server and where candidates come
      from:
      `go test -tags live -run TestPublicServers -v ./wallet/asset/zec/zeclib/`.

### Other external data

- [ ] NEAR Intents: `chainBipIDs` in `wallet/intents/catalog.go` maps every
      1Click chain the release supports. Compare it with the live
      `/v0/tokens` catalog, and check the per-chain quote deadlines in
      `intentsDeadlines` (`wallet/core/near-intents.go`) for any newly
      mapped UTXO chain.
- [ ] UTXO checkpoints: append a mainnet checkpoint to
      `wallet/utxowallet/assets/btc.go`, `ltc.go` and `dash.go` for every
      interval mined since the last entry. Each spacing targets about three
      months of blocks, aligned to the chain's retarget period where it has
      one:

  | Chain | Spacing | Basis |
  | --- | --- | --- |
  | BTC | 14112 blocks | 7 retarget periods of 2016 |
  | LTC | 52416 blocks | 26 retarget periods of 2016 |
  | Dash | 52500 blocks | no retarget period (retargets every block) |

  Cross-check each hash against two explorers. With the height and hash
  in place,
  `go test -tags livenet -run TestCheckpointRecords -v ./wallet/utxowallet/spv/`
  prints the full record: header, filter header and the difficulty
  entries of the blocks below it (one on LTC, 23 on Dash). Then sync
  through the new entries with
  `go test -tags livenet -run TestAnchorHeaderSync ./wallet/utxowallet/electrum/`.
  Never remove or move an entry: the first one is the launch anchor
  the electrum header store starts from, and `DefaultWalletBirthday`
  stays pinned just above it. Testnets keep their single anchor.
- [ ] Zcash birthday anchors: `mainnetAnchors` and `testnetAnchors` in
      `wallet/asset/zec/zeclib/birthday.go` cap the birthday a server can
      report for a new wallet, and the cap's extra scan grows with the age
      of the last anchor. Mainnet needs an anchor at the activation of
      every network upgrade and one every 315,000 blocks after the latest
      activation (`anchorInterval`, about three months at the 25-second
      spacing; an upgrade that changes the spacing changes the interval in
      blocks). An activation that falls on an interval is one entry, the
      activation. Interval anchors are counted from NU7 (3,543,405); the
      span between NU6.3 and NU7 has none on purpose, since one there would
      only shorten the scan for birthdays in the days before NU7. The first
      interval anchor is due at height 3,858,405, around 2027-02-05. Testnet needs the activations only. For each
      anchor due:

  1. Append an entry with the height, the spacing after it, the
     upgrade's name for an activation, and a time of zero. For an
     activation, take the spacing from `pow_target_spacing` in
     `src/consensus.rs` of the `zcash_protocol` version pinned in
     `wallet/asset/zec/zeclib/rust/Cargo.lock`: today
     `POST_BLOSSOM_POW_TARGET_SPACING` (75 s) before NU7 and
     `POST_NU7_POW_TARGET_SPACING` (25 s) from NU7. A spacing too small
     raises the cap too fast, and no test checks it.
  2. Run
     `go test -tags live -count=1 -run TestBirthdayAnchorTimes -v ./wallet/asset/zec/zeclib/`.
     The failure reports the block time each built-in server has for
     the height. On mainnet, take it only when servers of two
     independent operators agree (zec.rocks and stardust.rest today;
     the five `zec.rocks` host names are one operator). Testnet lists
     one server. Write the time into the entry.
  3. Run the live test again, which must pass on every server, and
     `go test -count=1 -run TestBirthdayAnchor ./wallet/asset/zec/zeclib/`
     with and without `-tags zec`. It checks the entry against the
     anchor before it, which catches gross errors only, and with
     `-tags zec` the activation against librustzcash.

  Never move or remove an entry.

### Go toolchain and dependencies

- [ ] `GO_VERSION` and `GO_SHA256` in `release/Dockerfile` name the newest
      patch release of their Go minor version.
- [ ] The Vulnerability check workflow passes on `master`. It scans with that
      Go version and the build tags releases use.

### Documentation

- [ ] README: roadmap reflects what shipped and what is next; build
      commands, toolchain requirements (the `go` line in `go.mod`, Node in
      `release/Dockerfile`) and the design notes match the code; links in
      the Documentation section resolve.

### Translations

Every supported language is complete when the branch is forked, apart from
plural rows deferred for the language (below). The
supported languages are the tags in `languages` in
`wallet/appserver/locales/locales.go`, one `<lang>.json` file each.
Translation takes lead time, so
it starts once the release's UI strings stop changing on `master`.

The desktop and mobile bundles translate through `t()`, `tvar()` and
`tplural()` (`wallet/appserver/shared/src/intl.ts`). Those look
keys up in the map that `POST /api/locale` returns, and that map holds only
the keys defined in English (`wallet/appserver/locales/en-US.json`). A key
used in code but missing from English displays its own text in every
language, and `translationsreport` does not see it. `tplural()` never looks up
the key it is given: in every language it appends `_one` for a count of
exactly 1 shown without decimals and `_other` for any other count, the
English plural rules, and falls back to `_other` for a key with no `_one`
form.

- [ ] Every key passed to those functions in `desktop/src`, `mobile/src` and
      `shared/src` has an English entry. That includes keys reached through
      label maps: theme, sidebar, activity filter and transaction type
      labels. For a `tplural()` key the entries are the suffixed keys:
      English supplies `_other`, and `_one` where the wording differs at 1.
      A language translates the same two forms, chosen by English rules.
      Where those two cannot be right for the language (Polish and Arabic;
      see "Adding a string" in `docs/desktop-ui-dev.md`), its plural rows
      are deferred: they stay
      untranslated and those strings show English until per-language plural
      forms are supported. The rows whose `id` ends in `_one` or `_other`
      are the plural rows. Two texts shown only for counts above one,
      `activate_available_networks` (`{{ ticker }} · available on {{ n }}
      networks`) and `{{ n }} networks`, need wording that suits every such
      count in a language with more than one form above one (Arabic has
      separate forms for 2, 3 to 10, 11 to 99 and 100), or the same deferral.
- [ ] Every language translates every English key, apart from its deferred
      plural rows, and every core notification.
      `go run ./wallet/cmd/translationsreport` writes
      `worksheets/<lang>.json` with each language's missing entries.
      Changing the English text of a core notification needs a `Version`
      bump on its `subject` or `template` in `originLocale`
      (`wallet/core/locale_ntfn.go`): a translation with a lower `Version`
      is then reported as missing, and the entry `-format` prints for it
      carries the new `Version`. Once the `translation` fields are filled in,
      `go run ./wallet/cmd/translationsreport -format worksheets/<lang>.json`
      checks every row and prints the entries. It rejects a row with an
      empty translation, or a `js` row with an empty `english`, and then
      prints nothing, so deferred rows are
      removed from the copy of the worksheet passed to `-format`; their
      entries stay absent from the language's file, and the next worksheet
      lists them again. The printed entries go in place as follows:
  - `js` entries, printed as JSON members with a comma between each, go in
    `wallet/appserver/locales/<lang>.json`. Add a comma after the file's
    last member, paste the block before the closing brace, then run
    `go test ./wallet/appserver/locales -update` to restore the sorted
    order. For the rows with a short key (one whose English entry has
    text), `-format` also prints the English each was translated from.
    Those members go in `wallet/appserver/locales/<lang>.source.json` the
    same way, creating the file if the language has none.
    `TestOtherLanguages` in `wallet/appserver/locales/locales_test.go`
    fails until each short key the language translates is recorded there
    with its current English text. A language listed in `baselinePairs` in
    that test holds only the entries converted from the old Go maps, and a
    new entry in one of those fails until the literal and its pair count
    are updated with it. The tests do not require a language to be
    complete: rerunning `go run ./wallet/cmd/translationsreport` afterwards
    confirms it, when the language's worksheet lists only its deferred
    rows.
  - `notifications` entries go in `wallet/core/locale_ntfn.go`. An entry
    printed as a topic and field name followed by an `intl.Translation`
    value, such as `TopicSendError template` after a `Version` bump, is not
    Go to paste: the value replaces that `subject` or `template` field
    inside the topic's existing entry in the language's map.

## 2. Fork the release branch

- [ ] Fork from the tip of upstream `master`:

  ```bash
  git fetch upstream
  git push upstream upstream/master:refs/heads/release-vX.Y
  ```

- [ ] On `master`, bump to the next minor with a `-pre` suffix (for example
      `X.Y+1.0-pre`) in `wallet/app/version.go` (see
      [Version locations](#version-locations)).

## 3. Before tagging

Repeat for every tag, release candidates included, on `release-vX.Y`.

- [ ] Every fix intended for the release is cherry-picked from `master`, and
      CI is green on the branch.
- [ ] Set every location in [Version locations](#version-locations) to the
      tag's version.
- [ ] XMR libraries: the prebuilt `libmonero_wallet2_api_c` libraries are
      hosted on their own GitHub release, tagged `xmr-libs-<monero_c
      version>-caribou.<n>` and separate from the app release.
      `wallet/asset/xmr/lib/SHA256SUMS` names that release on its
      `# Release:` line and pins every library's hash. If the monero_c pin
      changed, rebuild the libraries, then run
      `wallet/asset/xmr/publish-libs.sh --publish`, which creates the
      release, uploads the assets and rewrites `SHA256SUMS`; commit the
      result. The release scripts never download the libraries (see
      [Build](#4-build)), so the installers do not depend on this release.
      The snap workflow and source builds do: they download from the named
      release on `bisoncraft/caribou` without credentials, so it has to be
      published, not a draft, before the snap is built. A request for
      `https://github.com/bisoncraft/caribou/releases/download/<release>/libmonero_wallet2_api_c-linux-amd64.tar.xz`
      returns the asset once it is.
- [ ] Translations: any string added or changed by a cherry-pick is
      translated in every language (see [Translations](#translations)).
- [ ] README: changes made on `master` since the fork are cherry-picked.
- [ ] Website: changes for this release are prepared in `caribou-site`
      (see [Website](#website)), ready to deploy once the release is public.
- [ ] Release notes are drafted in a file for `release.sh --notes <file>`.
      Without `--notes`, GitHub generates a list of the pull requests since
      the previous release, which needs a human-written summary on top; with
      no previous release, that list is every pull request in the
      repository.
- [ ] Web assets, as the last commit before the tag. `dist/` is ignored, so
      the files are force-added; build with the Node version pinned in
      `release/Dockerfile` so the committed bundle matches the shipped one:

  ```bash
  cd wallet/appserver
  npm ci && npm run build
  git add -f desktop/dist mobile/dist
  git commit -m "release: build web assets for vX.Y.Z"
  ```

  The release scripts rebuild the bundle from source, so the committed copy
  serves `go build` and `go install` from the tag and the mobile bind
  scripts. Any later cherry-pick that touches the UI means rebuilding and
  recommitting before the next tag.
- [ ] Tag the release commit and push the tag:

  ```bash
  git tag -s vX.Y.Z -m "vX.Y.Z"
  git push upstream vX.Y.Z
  ```

## 4. Build

- [ ] XMR libraries on the build host: the release scripts copy them from
      `wallet/asset/xmr/lib/<platform>/` (or `--xmr-libs <dir>`) and check
      them against the `SHA256SUMS` at the tag; they never download. Where
      `lib/` is already populated, `cd wallet/asset/xmr/lib && sha256sum -c
      SHA256SUMS` confirms it matches; otherwise
      `cd wallet/asset/xmr && ./fetch-libs.sh --all` downloads and verifies
      them. Every platform is needed, including `linux-arm64`, which only the
      command-line archives use.
- [ ] Builder image: the scripts build the Docker image only when it is
      missing or `--build-image` is passed. They stop when the image's Go
      is not the `GO_VERSION` in `release/Dockerfile`, but notice no other
      change to that file, so pass `--build-image` on the first build after
      one.
- [ ] Release signing key: `release.sh` signs `SHA256SUMS` with
      `GPG_KEY_ID` from `release/.env/env.sh`, or with the default secret
      key when that is blank. With neither, it warns and writes no
      `SHA256SUMS.asc`. The public key and its fingerprint are published
      in the repository and on the caribou-site download page
      (`templates/pages/download.tmpl`). `--no-sign` cannot skip only the
      manifest signature: it is forwarded to every package script and also
      disables Windows and macOS code signing.
- [ ] `release/release.sh vX.Y.Z --publish --notes <file>` builds every
      desktop platform and, through `release/package-cli.sh`, the
      command-line archives; writes one `SHA256SUMS` covering every file,
      and `SHA256SUMS.asc`; and opens a draft GitHub release with the
      artifacts attached. The command-line archives are `wallet/cmd/caribou`
      with XMR for linux/amd64 and linux/arm64 (`.tar.gz`), darwin/amd64 and
      darwin/arm64 (`.zip`, signed and notarized) and windows/amd64 (`.zip`,
      signed). A notarization ticket cannot be stapled to a zip, so
      Gatekeeper fetches it online when the binary first runs. After the
      upload, `release.sh` compares the asset names GitHub stored with
      `dist/` and stops on any difference, since GitHub renames some
      characters in asset names without documenting which. The names the
      scripts produce avoid the one known case, `~`: the `.deb` file name
      carries `1.2.0-rc1` while its control file keeps `1.2.0~rc1`.
- [ ] Android is part of the same run: `release.sh` calls
      `release/package-android.sh`, which adds the signed
      `caribou-X.Y.Z-android-arm64.apk` to `dist/` and leaves the Android App
      Bundle for Google Play in `release/out/X.Y.Z/android/`. Its version
      code is the commit count of the tag. Where Google Play has already
      seen that number or a higher one, pass `--android-build <N>` with the
      next free one. A rerun with `--skip-android` leaves the APK out of
      `dist/` and `SHA256SUMS`.
- [ ] iOS, on a Mac with the pinned Xcode and XcodeGen
      (`release/package-ios.sh` names them) and Go at the `GO_VERSION` in
      `release/Dockerfile` or a later patch release of it, signed into
      Xcode with an Apple ID that holds the Admin or Account Holder role on
      the team. The two iOS XMR libraries come from
      `wallet/asset/xmr/fetch-libs.sh`. Zcash
      needs Rust at the version `release/Dockerfile` pins (`RUST_VERSION`)
      with the targets `aarch64-apple-ios`, `aarch64-apple-ios-sim` and
      `x86_64-apple-ios`.
      `release/package-ios.sh vX.Y.Z` builds, signs and checks
      `release/out/X.Y.Z/ios/Caribou-X.Y.Z-<build>.ipa`. Nothing from it goes
      into the GitHub release.

## 5. Verify

- [ ] Linux: `release/package-linux.sh vX.Y.Z --test-install` installs the
      `.deb` in a clean container; launch the installed app on a desktop.
- [ ] Windows: run the `-setup.exe` on a Windows machine, confirm the
      signature in the file's Properties, launch, then uninstall.
- [ ] macOS: on an Apple Silicon Mac, open both `.dmg` files (the x86_64
      build under Rosetta), confirm Gatekeeper accepts them, launch; find an
      Intel Mac tester when one is available.
- [ ] Command-line archives: extract each one and run `caribou --version` on
      its platform, linux/arm64 on arm64 hardware. The Windows binary has no
      console, so run `caribou.exe --version | more` to see its output, or
      read the version from the Details tab of the file's properties. On a
      Mac, run the binary from a zip downloaded with a browser, so the
      quarantine attribute is set, which confirms Gatekeeper accepts the
      online notarization ticket.
- [ ] Android: install the APK on an arm64 phone that has the previous
      release (`adb install -r`), confirm it installs over it with the
      wallet intact, then create a wallet on a clean install, send and
      receive, and check biometric unlock. `apksigner verify --print-certs`
      on the APK prints the fingerprint in
      `release/android/app-signing-cert.sha256`.
- [ ] iOS: `release/package-ios.sh vX.Y.Z --upload-only` uploads the build
      from section 4 without building again. Confirm the build
      reaches TestFlight (`xcrun altool --build-status`, as described in
      `wallet/ios/README.md`), install it from TestFlight and run the same
      wallet checks.
- [ ] Verify `SHA256SUMS.asc` with the release signing key.

## 6. Publish

- [ ] Publish the draft GitHub release.
- [ ] Run the "Build and Publish Snap Package" workflow for the tag with
      `publish` enabled.
- [ ] Deploy the website changes (`caribou-site/docs/deploying.md`).
- [ ] Google Play: `release/publish-play.sh vX.Y.Z` uploads the bundle as a
      draft release on the internal testing track. Roll it out to the
      testers in the Play Console, install it from Play on a phone, and
      promote it to production there once it checks out. A phone with the
      APK from the GitHub release installed takes the Play build as an
      update, and the reverse, since both carry the app signing key. If the
      script reports that the commit got no clear answer, check the track
      in the Play Console before running it again.
- [ ] App Store: in App Store Connect, set the version string to `X.Y.Z`,
      select the uploaded build and submit it for review.

## Version locations

On the release branch, each location carries the version of the tag being
made; on `master`, the next minor with `-pre`.

| File | Field | Release-branch value |
| --- | --- | --- |
| `wallet/app/version.go` | `Version` | `X.Y.Z[-rcN]+release.local` |

The release scripts override `Version` at build time with the tag's
version, through the linker (`-X` in `go_ldflags`, `release/common.sh`). The
checked-in value is what `go build` and `go install` from the tag report.

Derived from the tag at build time, no edit needed:

- `wallet/android/app/build.gradle` (`versionName`, `versionCode`):
  `package-android.sh` passes the tag's version and the commit count as
  Gradle properties. The checked-in defaults serve builds from source.
- `wallet/ios/project.yml` (`MARKETING_VERSION`, `CURRENT_PROJECT_VERSION`):
  `package-ios.sh` passes the tag's `X.Y.Z` and the commit count to
  `wallet/ios/release.sh`.

- `release/darwin/electron/package.json` (`0.0.0`; `package.js` receives
  `--version` and `--build-version`).
- `release/linux/control.in` and `release/linux/snapcraft.yaml.in`
  (`@VERSION@`).
- `release/windows/caribou.nsi` (`VERSION_NUM`).
- `wallet/cmd/caribou/winres.json` and `wallet/cmd/caribou-desktop/winres.json`:
  `package-cli.sh` and `package-windows.sh` regenerate the resource objects
  with the tag's version (`windows_resources` in `release/common.sh`). The
  checked-in values and `rsrc_windows_*.syso` objects serve source builds
  only.
- `release/linux/org.bisoncraft.caribou.metainfo.xml` has no `<releases>`
  element; if one is added, it needs an entry per release.

Not tied to the app version:

- `UserAgentVersion` in `wallet/utxowallet/spv/neutrino.go`, advertised to
  P2P peers, and `userAgent` in `wallet/utxowallet/electrum/node.go`, sent
  in `server.version`.
- The `version` fields of the npm workspace `package.json` files, which are
  never published.

## Website

The site lives in the `caribou-site` repository and is deployed by hand
(`docs/deploying.md` there).

- [ ] Download page: `internal/content/download_cards.go` links each
      installer the release publishes (`.deb`, `-setup.exe`, `.dmg`) under
      its exact asset name. The page links installers only.
- [ ] Supported assets: `internal/content/holdings.go` matches the assets
      the release ships.
- [ ] Legal: if the release adds a third-party service (a swap venue, an
      on-ramp, a new data source), review the privacy policy
      (`content/legal/`) and terms (`templates/legal/`).
