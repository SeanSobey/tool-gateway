// The brand: names and logo, read at start from ./brand/brand.json (decision D48).
// The core serves /brand/ from a configured folder, or the default brand built into the UI
// (public/brand/). Colours come from ./brand/brand.css, linked in index.html.

import defaultLogo from './default-logo.svg';

export interface Brand {
  /** Shown beside the logo and as the page title. */
  productName: string;
  /** Where space is short: the mobile navigation's heading. */
  shortName: string;
  logoUrl: string;
  logoAlt: string;
  /** The page's icon; the logo when the brand names none. */
  faviconUrl: string;
}

/** The brand when brand.json cannot be read: the default brand, with its logo built in. */
export const DEFAULT_BRAND: Brand = {
  productName: 'AI Tool Gateway',
  shortName: 'Tool Gateway',
  logoUrl: defaultLogo,
  logoAlt: 'AI Tool Gateway',
  faviconUrl: defaultLogo,
};

export const BRAND_BASE = './brand/';

/** What brand.json may hold. Anything else in it is ignored. */
interface BrandFile {
  product_name?: unknown;
  short_name?: unknown;
  logo?: { file?: unknown; alt?: unknown };
  favicon?: unknown;
}

const text = (v: unknown, max: number): string | null =>
  typeof v === 'string' && v.trim() !== '' && v.length <= max ? v.trim() : null;

/**
 * A file in the brand folder: a plain name such as `logo.svg`, never a path or a URL, so a
 * brand.json cannot make the page load something from elsewhere.
 */
const fileName = (v: unknown): string | null =>
  typeof v === 'string' && /^[A-Za-z0-9][A-Za-z0-9._-]{0,99}\.(svg|png|webp|jpg|jpeg|ico)$/i.test(v) ? v : null;

/** Turns a parsed brand.json into a Brand; each missing or unusable field takes its default. */
export function brandFrom(json: unknown, base = BRAND_BASE): Brand {
  const f = (json && typeof json === 'object' ? json : {}) as BrandFile;
  const productName = text(f.product_name, 80) ?? DEFAULT_BRAND.productName;
  const logoFile = fileName(f.logo?.file);
  const favicon = fileName(f.favicon);
  const logoUrl = logoFile ? `${base}${logoFile}` : DEFAULT_BRAND.logoUrl;
  return {
    productName,
    shortName: text(f.short_name, 40) ?? productName,
    logoUrl,
    logoAlt: text(f.logo?.alt, 120) ?? (logoFile ? productName : DEFAULT_BRAND.logoAlt),
    faviconUrl: favicon ? `${base}${favicon}` : logoUrl,
  };
}

/**
 * Reads brand.json. Any failure (missing, not JSON, unreachable) gives the default brand
 * and logs nothing: the page still works, and nothing about the request is printed.
 */
export async function loadBrand(doFetch: typeof fetch = (i, init) => fetch(i, init), base = BRAND_BASE): Promise<Brand> {
  try {
    const res = await doFetch(`${base}brand.json`, {
      cache: 'no-cache',
      credentials: 'omit',
      referrerPolicy: 'same-origin',
      headers: { Accept: 'application/json' },
    });
    if (!res.ok) return DEFAULT_BRAND;
    return brandFrom(await res.json(), base);
  } catch {
    return DEFAULT_BRAND;
  }
}

/** Sets the page title and icon from the brand. */
export function applyBrand(brand: Brand, doc: Document = document): void {
  doc.title = brand.productName;
  let icon = doc.querySelector<HTMLLinkElement>('link[rel="icon"]');
  if (!icon) {
    icon = doc.createElement('link');
    icon.rel = 'icon';
    doc.head.appendChild(icon);
  }
  icon.href = brand.faviconUrl;
}
