import '@fontsource-variable/inter';
import './styles/brand-contract.css';
import './styles/tokens.css';
import './styles/base.css';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { HashRouter } from 'react-router-dom';
import { createDefaultClient } from './api/ApiContext';
import { App } from './App';
import { AppProviders } from './AppProviders';
import { applyBrand, loadBrand } from './brand/brand';

// In http mode this also takes a sign-in code out of the address bar, before the router
// reads the address.
const { client, mock, session } = createDefaultClient();

// The brand's names and logo are read before the shell first renders, so the page never
// shows another product's name. The colours are already applied: index.html links
// ./brand/brand.css before anything paints.
void loadBrand().then((brand) => {
  applyBrand(brand);
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <AppProviders client={client} mock={mock} session={session} brand={brand}>
        {/* Hash routing: the core serves one index.html, and deep links still work. */}
        <HashRouter>
          <App />
        </HashRouter>
      </AppProviders>
    </StrictMode>,
  );
});
