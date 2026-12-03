// Buddy firmware versions, read and ordered. This file imports nothing, so the
// tests run it under plain Node.

interface ParsedVersion {
  parts: number[];
}

const STAGES: Record<string, number> = { alpha: 0, a: 0, beta: 1, b: 1, rc: 2 };

/** Reads 6.4.0, 6.5.0-RC1, v8.0.3-beta, 8.0.2+16905. */
export const parseVersion = (
  text: string | undefined,
): ParsedVersion | undefined => {
  if (!text) return undefined;
  const base = text.trim().split('+')[0] ?? '';
  const m = /^v?(\d+)\.(\d+)(?:\.(\d+))?(?:[-_.]?([A-Za-z]+)[-_.]?(\d*))?/.exec(
    base,
  );
  if (!m) return undefined;
  const stageName = (m[4] ?? '').toLowerCase();
  const stage = stageName === '' ? 3 : (STAGES[stageName] ?? 0);
  return {
    parts: [
      Number(m[1]),
      Number(m[2]),
      Number(m[3] ?? 0),
      stage,
      m[5] === undefined || m[5] === '' ? 0 : Number(m[5]),
    ],
  };
};

/** -1, 0 or 1; undefined when either side is not a version. */
export const compareVersions = (
  a: string | undefined,
  b: string | undefined,
) => {
  const pa = parseVersion(a);
  const pb = parseVersion(b);
  if (!pa || !pb) return undefined;
  for (let i = 0; i < pa.parts.length; i++) {
    const x = pa.parts[i] ?? 0;
    const y = pb.parts[i] ?? 0;
    if (x !== y) return x < y ? -1 : 1;
  }
  return 0;
};
