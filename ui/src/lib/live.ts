import { createContext, useContext } from 'react';

/** How often live views poll, in ms; false switches polling off (tests do this). */
export const LiveIntervalContext = createContext<number | false>(4000);

export function useLiveInterval(): number | false {
  return useContext(LiveIntervalContext);
}
