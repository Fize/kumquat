import React from 'react';
import ReactDOM from 'react-dom/client';
import {BrowserRouter} from 'react-router-dom';
import {QueryClientProvider} from '@tanstack/react-query';
import {Tooltip} from 'radix-ui';
import {queryClient} from './api/queries';
import {I18nProvider} from './i18n';
import {ToastProvider} from './design';
import {SessionProvider} from './app/session';
import {ActivityProvider} from './app/activity';
import {App} from './app/App';
import './design/tokens.css';
import './design/components.css';
import './design/layout.css';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <BrowserRouter>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <Tooltip.Provider>
            <ToastProvider>
              <SessionProvider>
                <ActivityProvider>
                  <App />
                </ActivityProvider>
              </SessionProvider>
            </ToastProvider>
          </Tooltip.Provider>
        </I18nProvider>
      </QueryClientProvider>
    </BrowserRouter>
  </React.StrictMode>,
);
