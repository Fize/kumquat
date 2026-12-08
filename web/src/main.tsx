import React from 'react';
import ReactDOM from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import App from './App';
import { AuthProvider } from './lib/auth';
import './index.css';
import { I18nProvider } from './lib/i18n';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <BrowserRouter>
      <I18nProvider><AuthProvider>
        <App />
      </AuthProvider></I18nProvider>
    </BrowserRouter>
  </React.StrictMode>
);
