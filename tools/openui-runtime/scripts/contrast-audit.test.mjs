import test from "node:test";
import assert from "node:assert/strict";
import { readFile, access } from "node:fs/promises";
import { resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const runtimeRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const viewerCssPath = resolve(runtimeRoot, "src/viewer.css");

function parseHex(hex) {
  const clean = hex.trim();
  assert.match(clean, /^#[0-9a-f]{6}$/i, `Expected 6-digit hex color, got: ${hex}`);
  const value = Number.parseInt(clean.slice(1), 16);
  return [(value >> 16) & 0xff, (value >> 8) & 0xff, value & 0xff];
}

function relativeLuminance(rgb) {
  const [r, g, b] = rgb.map(channel => {
    const c = channel / 255;
    return c <= 0.04045 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrastRatio(fg, bg) {
  const l1 = relativeLuminance(Array.isArray(fg) ? fg : parseHex(fg));
  const l2 = relativeLuminance(Array.isArray(bg) ? bg : parseHex(bg));
  const lighter = Math.max(l1, l2);
  const darker = Math.min(l1, l2);
  return (lighter + 0.05) / (darker + 0.05);
}

function mixSrgb(fgHex, bgHex, fgWeight) {
  const fg = parseHex(fgHex);
  const bg = parseHex(bgHex);
  return fg.map((v, index) => v * fgWeight + bg[index] * (1 - fgWeight));
}

function parseRootTokens(css, selector) {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const match = css.match(new RegExp(`${escaped}\\s*\\{([^}]*)\\}`));
  assert.ok(match, `Missing CSS rule block for ${selector}`);
  const tokens = {};
  for (const [, name, value] of match[1].matchAll(/(--oui-[a-z0-9-]+)\s*:\s*([^;]+);/gi)) {
    tokens[name.trim()] = value.trim();
  }
  return tokens;
}

const requiredTokens = [
  "--oui-ink",
  "--oui-muted",
  "--oui-faint",
  "--oui-surface",
  "--oui-border",
  "--oui-primary",
  "--oui-info",
  "--oui-success",
  "--oui-warning",
  "--oui-danger",
  "--oui-purple",
  "--oui-pink",
  "--oui-link",
  "--oui-tint-info",
  "--oui-tint-success",
  "--oui-tint-warning",
  "--oui-tint-danger",
  "--oui-tint-purple",
  "--oui-tint-pink",
  "--oui-solid-primary",
  "--oui-solid-danger",
  "--oui-solid-success",
  "--oui-solid-ink",
];

const semanticRoles = ["info", "success", "warning", "danger", "purple", "pink"];
const buttonRoles = ["primary", "danger", "success"];

test("viewer.css defines all light and dark semantic tokens and meets WCAG 2.2 AA contrast", async () => {
  const css = await readFile(viewerCssPath, "utf8");
  const modes = [
    { name: "light", tokens: parseRootTokens(css, ":root"), baseBg: "#ffffff" },
    { name: "dark", tokens: parseRootTokens(css, ':root[data-appearance="dark"]'), baseBg: "#141b26" },
  ];

  for (const { name, tokens, baseBg } of modes) {
    for (const token of requiredTokens) {
      assert.ok(tokens[token], `Missing ${token} in ${name} mode`);
    }

    const surface = tokens["--oui-surface"];
    const ink = tokens["--oui-ink"];
    const assertPair = (label, fg, bg, minRatio) => {
      const ratio = contrastRatio(fg, bg);
      assert.ok(
        ratio >= minRatio,
        `[${name}] ${label} contrast ${ratio.toFixed(2)}:1 is below WCAG 2.2 minimum ${minRatio}:1`,
      );
    };

    // Base text tokens on base background and --oui-surface (SC 1.4.3 >= 4.5:1)
    for (const token of ["--oui-ink", "--oui-muted", "--oui-faint"]) {
      assertPair(`${token} on base`, tokens[token], baseBg, 4.5);
      assertPair(`${token} on --oui-surface`, tokens[token], surface, 4.5);
    }

    // Semantic foreground tokens on base background and --oui-surface (SC 1.4.3 >= 4.5:1)
    for (const token of [
      "--oui-primary",
      "--oui-info",
      "--oui-success",
      "--oui-warning",
      "--oui-danger",
      "--oui-purple",
      "--oui-pink",
      "--oui-link",
    ]) {
      assertPair(`${token} on base`, tokens[token], baseBg, 4.5);
      assertPair(`${token} on --oui-surface`, tokens[token], surface, 4.5);
    }

    // Semantic surface tints: both --oui-ink and matching foreground text >= 4.5:1
    for (const role of semanticRoles) {
      const tint = tokens[`--oui-tint-${role}`];
      const fg = tokens[`--oui-${role}`];
      assertPair(`--oui-ink on --oui-tint-${role}`, ink, tint, 4.5);
      assertPair(`--oui-${role} on --oui-tint-${role}`, fg, tint, 4.5);
    }

    // Solid buttons: text >= 4.5:1 (SC 1.4.3) and button fill vs surface/base >= 3:1 (SC 1.4.11)
    const solidInk = tokens["--oui-solid-ink"];
    for (const role of buttonRoles) {
      const solidBg = tokens[`--oui-solid-${role}`];
      const accent = tokens[`--oui-${role}`];
      assertPair(`--oui-solid-ink on --oui-solid-${role}`, solidInk, solidBg, 4.5);
      assertPair(`--oui-solid-${role} on --oui-surface (non-text)`, solidBg, surface, 3.0);
      assertPair(`--oui-solid-${role} on base (non-text)`, solidBg, baseBg, 3.0);

      // Outline/ghost/selected borders & icons (SC 1.4.11 >= 3:1)
      assertPair(`--oui-${role} boundary on --oui-surface`, accent, surface, 3.0);

      // Soft button: color-mix(in srgb, accent 12%, transparent) over base and --oui-surface (SC 1.4.3 >= 4.5:1)
      assertPair(`--oui-${role} on soft(--oui-${role}, base)`, accent, mixSrgb(accent, baseBg, 0.12), 4.5);
      assertPair(`--oui-${role} on soft(--oui-${role}, --oui-surface)`, accent, mixSrgb(accent, surface, 0.12), 4.5);
    }
  }
});

test("OpenUI components contain zero hardcoded light-only semantic hex colors or pastel tints", async () => {
  const componentFiles = [
    "src/components/controls.tsx",
    "src/components/native-action-ui.tsx",
    "src/components/content.tsx",
    "src/components/layout.tsx",
    "src/components/control-extras.tsx",
    "src/components/charts.tsx",
    "src/components/svg.tsx",
  ];
  const forbiddenHexes = [
    "#1d4ed8",
    "#b91c1c",
    "#166534",
    "#2563eb",
    "#245fba",
    "#18734d",
    "#936015",
    "#b43245",
    "#7945b7",
    "#b5357a",
    "#eaf2ff",
    "#e8f6ed",
    "#fff4df",
    "#ffedf0",
    "#f2ebff",
    "#ffedf6",
  ];

  for (const relPath of componentFiles) {
    const source = await readFile(resolve(runtimeRoot, relPath), "utf8");
    const lower = source.toLowerCase();
    for (const hex of forbiddenHexes) {
      assert.ok(
        !lower.includes(hex),
        `${relPath} still contains hardcoded light-only color ${hex}`,
      );
    }
  }
});

test("shared tokens.ts exports canonical semantic maps and preserves arbitrary safeColor values", async () => {
  const mod = await import("../src/components/tokens.ts");

  assert.equal(mod.safeColor("info"), mod.ouiTokens.info);
  assert.equal(mod.safeColor("danger"), mod.ouiTokens.danger);
  assert.equal(mod.safeColor("link"), mod.ouiTokens.link);
  assert.equal(mod.safeColor("info", { background: true }), mod.ouiTokens.tintInfo);
  assert.equal(mod.safeColor("danger", { background: true }), mod.ouiTokens.tintDanger);
  assert.equal(mod.safeColor("surface", { background: true }), mod.ouiTokens.surface);

  // Non-goal: arbitrary user-supplied hex/RGB/named colors must not be rewritten.
  assert.equal(mod.safeColor("#abcdef"), "#abcdef");
  assert.equal(mod.safeColor("rgb(12, 34, 56)"), "rgb(12, 34, 56)");
  assert.equal(mod.safeColor("rebeccapurple"), "rebeccapurple");

  // Unsafe values fall back safely.
  assert.equal(mod.safeColor("url(javascript:alert(1))"), undefined);
  assert.equal(mod.safeColor("url(javascript:alert(1))", { fallback: mod.ouiTokens.ink }), mod.ouiTokens.ink);

  for (const role of semanticRoles) {
    assert.match(mod.semanticTints[role], new RegExp(`^var\\(--oui-tint-${role},`));
    assert.equal(mod.badgeTints[role], mod.semanticTints[role]);
    assert.equal(mod.pressableBackgrounds[role], mod.semanticTints[role]);
  }
  assert.equal(mod.badgeTints.neutral, mod.ouiTokens.surface);
});

test("built dist/viewer.html and dist/viewer.css include semantic tokens and satisfy bundle guardrails", async t => {
  const htmlPath = resolve(runtimeRoot, "dist/viewer.html");
  const cssPath = resolve(runtimeRoot, "dist/viewer.css");
  try {
    await access(htmlPath);
    await access(cssPath);
  } catch {
    if (process.env.OPENUI_REQUIRE_DIST === "1") {
      assert.fail("dist/viewer.html and dist/viewer.css must exist when OPENUI_REQUIRE_DIST=1");
    }
    t.skip("dist/ build outputs are gitignored and not built in this environment");
    return;
  }

  const [html, css] = await Promise.all([readFile(htmlPath, "utf8"), readFile(cssPath, "utf8")]);
  assert.ok(Buffer.byteLength(html) <= 12 * 1024 * 1024, "dist/viewer.html exceeds 12 MiB limit");
  assert.ok(html.includes('http-equiv="Content-Security-Policy"'), "dist/viewer.html missing strict CSP");
  assert.ok(html.includes("default-src 'none'"), "dist/viewer.html missing default-src 'none' CSP");

  for (const token of requiredTokens) {
    assert.ok(css.includes(token), `dist/viewer.css missing ${token}`);
    assert.ok(html.includes(token), `dist/viewer.html missing ${token}`);
  }
  assert.match(css, /:root\[data-appearance=["']?dark["']?\]/, "dist/viewer.css missing dark appearance selector");
});
