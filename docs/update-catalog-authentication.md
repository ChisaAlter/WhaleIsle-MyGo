# Native update catalog trust

Release builds embed publisher-owned Ed25519 public keys in the desktop binary.
Set the Go linker string `whaleisle/internal/desktop/update.nativeCatalogPublicKeys`
to one standard-base64 32-byte public key or a comma-separated key ring.
Provide keys only at build time, not in the installer's environment or in a feed.
No production private key belongs in this repository.

Publish the accepted final catalog bytes and a sibling with `.sig` appended to
the asset name. The sibling is the standard-base64 64-byte Ed25519 signature of
the **exact bytes** (including the trailing newline). Generate the signature
only after final installer, version, architecture and component acceptance.
GitHub and other configured mirrors serve identical bytes and signatures.
For an explicitly configured compatibility feed, case and naming follow the
same rule: `feed.json` plus `feed.json.sig`. An installable legacy entry must
also provide a SHA-256 digest and the exact file size. Neither unsigned legacy
metadata nor a version probe is a fallback for publisher verification.

## Bootstrap, rotation, and recovery

- An older client does not gain the ability to authenticate a publisher merely
  because a signature asset exists. Distribute the first pinned installer via
  an independently verified channel, verify its identity, and have users
  install it before enabling automatic delivery.
- Ship an overlap build trusting both current and replacement public keys.
  Deliver that build with the current trusted key. Switch release signing to
  the new key after the rollout; remove the old key from a subsequent build.
  If the only old key has been compromised, use an independently verified
  manual bootstrap, not an unsigned fallback.
- Builds without a trusted key cannot consume remote installer catalogs.
  Existing unsigned version-1 pause/staged records retain the user's update
  preference but do not resume or install. Refresh a valid signed catalog and
  choose the artifact again. Stale partial files are not automatically run.
- If release acceptance or either signature asset fails, leave the previous
  verified version available. Never replace the catalog with unsigned data.
