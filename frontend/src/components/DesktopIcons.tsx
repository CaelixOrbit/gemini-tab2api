import brandLogo from "../../../assets/logo-small.svg";

const paths = {
  eye: <><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12Z" /><circle cx="12" cy="12" r="3" /></>,
  eyeOff: <path d="m3 3 18 18M9.5 5.4Q10.8 5 12 5c6.5 0 10 7 10 7s-1 2-3 3.8M6 6.8C3.2 8.9 2 12 2 12s3.5 7 10 7c1.5 0 3-.4 4.4-1.1M9.9 9.9a3 3 0 0 0 4.2 4.2" />,
  pencil: <path d="m14 6 4 4m-15 11 5-1L21 7a2.8 2.8 0 0 0-4-4L4 16l-1 5Z" />,
  shuffle: <path d="M3 6h3c5 0 7 12 12 12h3m-3-3 3 3-3 3M3 18h3c1.5 0 3-1.5 4-3m4-6c1-1.5 2.5-3 4-3h3m-3-3 3 3-3 3" />,
  trash: <path d="M3 6h18M9 6V3h6v3M5 6l1 15h12l1-15m-9 4v7m4-7v7" />,
  external: <path d="M14 3h7v7m0-7L10 14M9 5H4a1 1 0 0 0-1 1v14a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-5" />,
  activity: <path d="M22 12h-4l-3 8L9 4l-3 8H2" />,
  globe: <><circle cx="12" cy="12" r="10" /><path d="M2 12h20M12 2a15 15 0 0 1 0 20 15 15 0 0 1 0-20Z" /></>,
  logs: <><rect x="4" y="3" width="16" height="18" rx="2" /><path d="M8 8h8M8 12h8M8 16h5" /></>,
  download: <path d="M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5" />,
  restart: <path d="M3 11a9 9 0 1 1 2 7M3 4v7h7" />,
  refresh: <path d="M20 11a8 8 0 0 0-14-4L3 10m0-6v6h6m-5 3a8 8 0 0 0 14 4l3-3m0 6v-6h-6" />,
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
  return <img className="brand-logo" src={brandLogo} alt="" width={24} height={24} draggable={false} />;
}

export function ChromiumLogo() {
  return (
    <svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none">
      <circle cx="12" cy="12" r="10" fill="#2D5EAE" />
      <path d="M12 2C16.07 2 19.57 4.43 21.13 7.92H12C9.79 7.92 8 9.71 8 11.92C8 12.66 8.2 13.35 8.55 13.94L4.23 6.46C6.02 3.77 8.82 2 12 2Z" fill="#4583DA" />
      <path d="M2 12C2 9.93 2.63 8.01 3.71 6.41L8.14 14.08C8.84 15.23 10.1 16 11.55 16H12L7.7 21.04C4.35 19.44 2 16 2 12Z" fill="#2D5EAE" />
      <path d="M12 22C10.45 22 8.99 21.65 7.68 21.02L12.04 15.96C14.23 15.94 16 14.16 16 11.96C10.42 15.13 9.08 13.86 8.42L21.13 7.92C21.69 9.16 22 10.54 22 12C22 17.52 17.52 22 12 22Z" fill="#8AB4F8" />
      <circle cx="12" cy="12" r="4.2" fill="white" />
      <circle cx="12" cy="12" r="3.2" fill="#2D5EAE" />
    </svg>
  );
}
