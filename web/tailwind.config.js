/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{js,ts,jsx,tsx}'],
  theme: {
    extend: {
      colors: {
        kumquat: {
          // Brand accent (terracotta / rust)
          'accent': '#C73B2A',
          'accent-hover': '#B03222',
          'accent-active': '#992A1C',
          'accent-soft': '#FDF0ED',
          'accent-fg': '#C73B2A',

          // Neutral Foreground
          fg: '#2C2C2C',
          'fg-secondary': '#6B6B6B',
          'fg-tertiary': '#9C9C9C',
          'fg-disabled': '#C8C5C0',

          // Neutral Background
          bg: '#FFFFFF',
          'bg-secondary': '#FAF9F7',
          'bg-tertiary': '#F4F2EE',
          'bg-hover': '#F0EEE9',
          'bg-disabled': '#EDEBE7',
          'bg-inverted': '#1C1B1A',

          // Stroke / Border
          stroke: '#E6E3DE',
          'stroke-secondary': '#D6D3CE',
          'stroke-soft': '#F0EEE9',

          // Status
          'success-bg': '#E8F5E9',
          'success-fg': '#2E7D32',
          'warning-bg': '#FFF8E1',
          'warning-fg': '#8D6E00',
          'danger-bg': '#FBE9E7',
          'danger-fg': '#C62828',
          'info-bg': '#E3F2FD',
          'info-fg': '#1565C0',

          // Sidebar specific
          'sidebar-bg': '#1C1B1A',
          'sidebar-fg': '#E8E6E1',
          'sidebar-fg-muted': '#8B8984',
          'sidebar-hover': 'rgba(255,255,255,0.08)',
          'sidebar-active': 'rgba(255,255,255,0.12)',
          'sidebar-border': 'rgba(255,255,255,0.06)',
        },
      },
      fontFamily: {
        sans: [
          '"Inter"',
          '-apple-system',
          'BlinkMacSystemFont',
          '"Segoe UI"',
          'system-ui',
          'sans-serif',
        ],
        mono: [
          '"SF Mono"',
          'SFMono-Regular',
          'Consolas',
          '"Liberation Mono"',
          'Menlo',
          'Courier',
          'monospace',
        ],
      },
      borderRadius: {
        kumquat: '8px',
        'kumquat-sm': '6px',
        'kumquat-lg': '12px',
        'kumquat-full': '9999px',
      },
      boxShadow: {
        'kumquat-card': '0 1px 3px rgba(28,27,26,0.06), 0 1px 2px rgba(28,27,26,0.04)',
        'kumquat-elevated': '0 4px 12px rgba(28,27,26,0.08), 0 2px 4px rgba(28,27,26,0.04)',
        'kumquat-dropdown': '0 8px 24px rgba(28,27,26,0.12)',
        'kumquat-sidebar': '1px 0 0 rgba(255,255,255,0.06)',
      },
    },
  },
  plugins: [require('@tailwindcss/forms')],
};
