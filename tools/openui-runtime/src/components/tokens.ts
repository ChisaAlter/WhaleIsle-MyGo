// Canonical semantic CSS custom property tokens shared across OpenUI runtime components.
// Light and dark values are defined in src/viewer.css under :root and :root[data-appearance="dark"].

export const ouiTokens = Object.freeze({
  ink: 'var(--oui-ink, #172337)',
  muted: 'var(--oui-muted, #526379)',
  faint: 'var(--oui-faint, #5d6d82)',
  surface: 'var(--oui-surface, #f3f6fa)',
  border: 'var(--oui-border, #d9e0e8)',
  primary: 'var(--oui-primary, #1d4ed8)',
  info: 'var(--oui-info, #1d56b0)',
  success: 'var(--oui-success, #166534)',
  warning: 'var(--oui-warning, #85520a)',
  danger: 'var(--oui-danger, #b4233a)',
  purple: 'var(--oui-purple, #6c39ad)',
  pink: 'var(--oui-pink, #a82468)',
  link: 'var(--oui-link, #1d56b0)',
  tintInfo: 'var(--oui-tint-info, #eaf2ff)',
  tintSuccess: 'var(--oui-tint-success, #e8f6ed)',
  tintWarning: 'var(--oui-tint-warning, #fff4df)',
  tintDanger: 'var(--oui-tint-danger, #ffedf0)',
  tintPurple: 'var(--oui-tint-purple, #f2ebff)',
  tintPink: 'var(--oui-tint-pink, #ffedf6)',
  solidPrimary: 'var(--oui-solid-primary, #1d4ed8)',
  solidDanger: 'var(--oui-solid-danger, #b91c1c)',
  solidSuccess: 'var(--oui-solid-success, #166534)',
  solidInk: 'var(--oui-solid-ink, #ffffff)',
});

export const semanticColors: Readonly<Record<string, string>> = Object.freeze({
  ink: ouiTokens.ink,
  muted: ouiTokens.muted,
  faint: ouiTokens.faint,
  surface: ouiTokens.surface,
  primary: ouiTokens.primary,
  info: ouiTokens.info,
  success: ouiTokens.success,
  warning: ouiTokens.warning,
  danger: ouiTokens.danger,
  purple: ouiTokens.purple,
  pink: ouiTokens.pink,
  link: ouiTokens.link,
  chart1: '#386cc9',
  chart2: '#188773',
  chart3: '#ad7226',
  chart4: '#8451bc',
  chart5: '#c15371',
  chart6: '#2484a6',
});

export const semanticTints: Readonly<Record<string, string>> = Object.freeze({
  info: ouiTokens.tintInfo,
  success: ouiTokens.tintSuccess,
  warning: ouiTokens.tintWarning,
  danger: ouiTokens.tintDanger,
  purple: ouiTokens.tintPurple,
  pink: ouiTokens.tintPink,
});

export const badgeTints: Readonly<Record<string, string>> = Object.freeze({
  neutral: ouiTokens.surface,
  ...semanticTints,
});

export const pressableBackgrounds: Readonly<Record<string, string>> = Object.freeze({
  ...semanticColors,
  ...semanticTints,
});

export function safeColor(value: unknown, options: { background?: boolean; fallback: string }): string;
export function safeColor(value: unknown, options?: { background?: boolean; fallback?: string }): string | undefined;
export function safeColor(value: unknown, options?: { background?: boolean; fallback?: string }): string | undefined {
  const fallback = options?.fallback;
  if (typeof value !== 'string') return fallback;
  const text = value.trim();
  if (options?.background && Object.hasOwn(semanticTints, text)) return semanticTints[text];
  if (Object.hasOwn(semanticColors, text)) return semanticColors[text];
  if (/^#[\da-f]{3,4}$|^#[\da-f]{6}$|^#[\da-f]{8}$/i.test(text)) return text;
  if (/^[a-z]+$/i.test(text)) return text;
  if (/^(?:rgb|rgba|hsl|hsla|hwb|lab|lch|oklab|oklch)\([\d\s.,%/+\-]+\)$/i.test(text)) return text;
  return fallback;
}
