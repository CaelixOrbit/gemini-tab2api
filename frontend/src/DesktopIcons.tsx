const paths = {
  activity: <path d="M22 12h-4l-3 8L9 4l-3 8H2" />,
  globe: <><circle cx="12" cy="12" r="10" /><path d="M2 12h20M12 2a15 15 0 0 1 0 20 15 15 0 0 1 0-20Z" /></>,
  settings: <>
    <path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.72l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.5a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.72V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.72l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.38a2 2 0 0 0-.73-2.73l-.15-.09a2 2 0 0 1-1-1.74v-.49a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.72V4a2 2 0 0 0-2-2Z" />
    <circle cx="12" cy="12" r="3" />
  </>,
  power: <path d="M12 2v10M18.4 6.6a9 9 0 1 1-12.8 0" />,
  window: <><rect x="3" y="5" width="18" height="14" rx="2" /><path d="M3 9h18M7 7h.01M10 7h.01" /></>,
  hide: <><rect x="3" y="4" width="18" height="16" rx="2" /><path d="M3 15h18m-11-6 2 2 2-2" /></>,
  minus: <path d="M5 12h14" />,
  close: <path d="m18 6-12 12M6 6l12 12" />,
  sun: <><circle cx="12" cy="12" r="4" /><path d="M12 2v2m0 16v2M4.9 4.9l1.4 1.4m11.4 11.4 1.4 1.4M2 12h2m16 0h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" /></>,
  moon: <path d="M20.9 13.4A9 9 0 1 1 10.6 3.1a7 7 0 0 0 10.3 10.3Z" />,
  copy: <><rect x="8" y="8" width="12" height="12" rx="2" /><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2" /></>,
  check: <path d="m5 12 4 4L19 6" />,
  arrow: <path d="M5 12h14m-7-7 7 7-7 7" />,
  info: <><circle cx="12" cy="12" r="9" /><path d="M12 11v5m0-8h.01" /></>,
  alert: <><path d="M10.3 4.6 3 17.2A2 2 0 0 0 4.7 20h14.6a2 2 0 0 0 1.7-2.8L13.7 4.6a2 2 0 0 0-3.4 0Z" /><path d="M12 9v4m0 4h.01" /></>,
  folder: <path d="M3 15V7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v1M3 15l2.3-4.5A1 1 0 0 1 6.2 10H21a1 1 0 0 1 .9 1.4L19.5 18a2 2 0 0 1-1.9 1H5a2 2 0 0 1-2-2Z" />,
};

export function Icon({ name, size = 16 }: { name: keyof typeof paths; size?: number }) {
  return (
    <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      {paths[name]}
    </svg>
  );
}

export function BrandLogo() {
  return (
    <svg aria-hidden="true" className="brand-logo" viewBox="0 0 24 24" fill="none">
      <rect x="2" y="3" width="20" height="18" rx="4.5" fill="var(--brand)" />
      <path d="M2 8.5H22" stroke="white" strokeOpacity="0.22" strokeWidth="1.5" />
      <circle cx="5.5" cy="5.8" r="1" fill="white" fillOpacity="0.85" />
      <circle cx="8.5" cy="5.8" r="1" fill="white" fillOpacity="0.45" />
      <path d="M8.5 13L11 15.5L8.5 18M12.5 17.5H16" stroke="white" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

export function BrowserLogo({ browser }: { browser: "" | "edge" | "chrome" }) {
  if (browser === "chrome") {
    return (
      <svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none">
        <circle cx="12" cy="12" r="10" fill="#4285F4" />
        <path d="M12 2C16.07 2 19.57 4.43 21.13 7.92H12C9.79 7.92 8 9.71 8 11.92C8 12.66 8.2 13.35 8.55 13.94L4.23 6.46C6.02 3.77 8.82 2 12 2Z" fill="#EA4335" />
        <path d="M2 12C2 9.93 2.63 8.01 3.71 6.41L8.14 14.08C8.84 15.23 10.1 16 11.55 16H12L7.7 21.04C4.35 19.44 2 16 2 12Z" fill="#34A853" />
        <path d="M12 22C10.45 22 8.99 21.65 7.68 21.02L12.04 15.96C14.23 15.94 16 14.16 16 11.96C10.42 15.13 9.08 13.86 8.42L21.13 7.92C21.69 9.16 22 10.54 22 12C22 17.52 17.52 22 12 22Z" fill="#FBBC05" />
        <circle cx="12" cy="12" r="4.2" fill="white" />
        <circle cx="12" cy="12" r="3.2" fill="#4285F4" />
      </svg>
    );
  }
  if (browser === "edge") {
    return (
      <svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none">
        <defs>
          <linearGradient id="edge-base" x1="0" y1="0" x2="1" y2="1">
            <stop offset="0" stopColor="#0C59A4" />
            <stop offset="1" stopColor="#114A8B" />
          </linearGradient>
          <linearGradient id="edge-wave" x1="0" y1="0" x2="1" y2="1">
            <stop offset="0" stopColor="#35C1F1" />
            <stop offset="1" stopColor="#1B9DE2" />
          </linearGradient>
        </defs>
        <circle cx="12" cy="12" r="9.5" fill="url(#edge-base)" />
        <path d="M21 12.5C21 7.25 16.97 3 12 3C7.03 3 3 7.25 3 12.5C3 14.9 3.85 17.08 5.25 18.75C4.8 16.5 5.6 13.6 8.2 12.2C10.5 11 13.2 11.3 14.5 12.4C15.1 12.9 15.5 13.6 15.5 14.4C15.5 15.6 14.5 16.4 13.4 16.4C11.9 16.4 10.9 15.2 10.9 13.8C10.9 13.5 10.95 13.2 11.05 12.9C9.5 13.5 8.6 15.1 8.8 16.9C9.1 19.3 11.2 21 13.8 21C17.9 21 21 17.2 21 12.5Z" fill="url(#edge-wave)" />
      </svg>
    );
  }
  return <Icon name="window" size={18} />;
}
