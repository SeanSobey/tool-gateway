import { createContext, useContext, type ReactNode } from 'react';
import { DEFAULT_BRAND, type Brand } from './brand';

const BrandContext = createContext<Brand>(DEFAULT_BRAND);

export function BrandProvider({ brand, children }: { brand: Brand; children: ReactNode }) {
  return <BrandContext.Provider value={brand}>{children}</BrandContext.Provider>;
}

/** The brand loaded at start (names and logo). */
export function useBrand(): Brand {
  return useContext(BrandContext);
}
