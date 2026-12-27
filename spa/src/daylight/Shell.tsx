import { createContext, Fragment, useCallback, useContext, useMemo, useState } from 'react';
import type { MouseEvent, ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { APPS } from './icons';
import type { AppId, IconName } from './icons';
import {
  AppIcon,
  cx,
  DESKTOP_QUERY,
  Icon,
  Menu,
  MenuItem,
  Overlay,
  TABLET_QUERY,
  useMedia,
} from './ui';

/** Up to two letters for the account's avatar: "Santi Gimenez" is SG, "alex" is A. */
export function initials(name: string): string {
  const words = name
    .trim()
    .split(/[\s._@-]+/)
    .filter(Boolean);
  return (
    (words[0]?.[0] ?? '?') + (words.length > 1 ? words[words.length - 1]![0] : '')
  ).toUpperCase();
}

export type ShellMode = 'phone' | 'tablet' | 'desktop';

export interface NavItem {
  label: string;
  href: string;
  icon?: IconName;
  /** Shown at the right of the sidebar row. */
  count?: number | string;
  current?: boolean;
  /** Instead of following `href`. */
  onClick?: () => void;
}

interface ShellValue {
  app: AppId;
  mode: ShellMode;
  /** Desktops: the reader put the sidebar away; PageHead offers it back. */
  sidebarHidden: boolean;
  /** Tablets open the drawer; desktops bring a hidden sidebar back. */
  openSidebar: () => void;
  /** Tablets: for sidebar content of your own, after a choice. */
  closeSidebar: () => void;
  dock: HTMLElement | null;
}
const ShellContext = createContext<ShellValue | null>(null);

export function useShellMode(): ShellMode {
  const tablet = useMedia(TABLET_QUERY);
  const desktop = useMedia(DESKTOP_QUERY);
  return desktop ? 'desktop' : tablet ? 'tablet' : 'phone';
}

export interface ShellProps {
  app: AppId;
  /** The sidebar's pages, in order. A `node` is content of your own, such as a tree. */
  nav: (NavItem | { key: string; node: ReactNode })[];
  /** The app's own lists under them ("Your lists"). */
  groups?: { title: string; items: NavItem[]; footer?: ReactNode }[];
  /** Kept at the bottom of the sidebar; in the account menu when there is one. */
  settings?: NavItem;
  /** Who is signed in. Their row (initials and name) ends the sidebar; its menu holds the profile page, Settings and Sign out. */
  account?: { name: string; profile?: NavItem; signOut?: () => void };
  /** The phone bar, three to five places; null hides it. */
  bar: NavItem[] | null;
  iconsOnly?: boolean;
  /** After a divider at the right of the phone bar. */
  barEnd?: ReactNode;
  navLabel?: string;
  /** Client-side navigation; without it links load normally. */
  navigate?: (href: string) => void;
  /** Extra content above Settings. */
  aside?: ReactNode;
  mainId?: string;
  mainClassName?: string;
  children: ReactNode;
}

/** Where a desktop remembers that the sidebar was put away, for every Daylight app on the host. */
const HIDDEN_KEY = 'dl-sidebar-hidden';
function storedHidden(): boolean {
  try {
    return localStorage.getItem(HIDDEN_KEY) === '1';
  } catch {
    return false;
  }
}

/** Sidebar from 1000 px (the reader can put it away), behind a button from 720 px, floating bar on phones. */
export function Shell(props: ShellProps) {
  const {
    app,
    nav,
    groups = [],
    settings,
    account,
    bar,
    iconsOnly,
    barEnd,
    navigate,
    aside,
    mainId = 'main',
    mainClassName,
    children,
  } = props;
  const mode = useShellMode();
  const label = props.navLabel ?? APPS.find((a) => a.id === app)!.name;
  const [drawer, setDrawer] = useState(false);
  const [hidden, setHiddenState] = useState(storedHidden);
  const setHidden = useCallback((on: boolean) => {
    setHiddenState(on);
    try {
      if (on) localStorage.setItem(HIDDEN_KEY, '1');
      else localStorage.removeItem(HIDDEN_KEY);
    } catch {
      /* private mode: for this visit only */
    }
  }, []);
  const [dock, setDock] = useState<HTMLElement | null>(null);
  if (drawer && mode !== 'tablet') setDrawer(false);

  const follow = (item: NavItem) => (event: MouseEvent) => {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return;
    if (item.onClick || navigate) event.preventDefault();
    setDrawer(false);
    if (item.onClick) item.onClick();
    else navigate?.(item.href);
  };
  /** Following a menu choice: no click event to read. */
  const go = (item: NavItem) => {
    setDrawer(false);
    if (item.onClick) item.onClick();
    else if (navigate) navigate(item.href);
    else window.location.assign(item.href);
  };
  const row = (item: NavItem) => (
    <a
      key={item.href + item.label}
      className="dl-nav"
      href={item.href}
      aria-current={item.current ? 'page' : undefined}
      onClick={follow(item)}
    >
      {item.icon && <Icon name={item.icon} />}
      <span>{item.label}</span>
      {item.count !== undefined && <small>{item.count}</small>}
    </a>
  );
  const sidebar = (
    <>
      <div className="dl-appname">
        <AppIcon app={app} />
        <span>{APPS.find((a) => a.id === app)!.name}</span>
        {mode === 'desktop' && (
          <button
            type="button"
            className="dl-iconbtn"
            aria-label="Hide sidebar"
            title="Hide sidebar"
            onClick={() => setHidden(true)}
          >
            <Icon name="sidebar-hide" />
          </button>
        )}
      </div>
      {nav.map((item) =>
        'node' in item ? <Fragment key={item.key}>{item.node}</Fragment> : row(item)
      )}
      {groups.map((g) => (
        <div key={g.title} role="group" aria-label={g.title}>
          <div className="dl-navhead">{g.title}</div>
          {g.items.map(row)}
          {g.footer}
        </div>
      ))}
      <div className="dl-spacer" />
      {aside}
      {account ? (
        <Menu
          label={`${account.name}: profile, settings and sign out`}
          className={cx(
            'dl-nav dl-account',
            (account.profile?.current || settings?.current) && 'is-current'
          )}
          align="start"
          items={
            <>
              {account.profile && (
                <MenuItem icon="person" onSelect={() => go(account.profile!)}>
                  {account.profile.label}
                </MenuItem>
              )}
              {settings && (
                <MenuItem icon={settings.icon ?? 'settings'} onSelect={() => go(settings)}>
                  {settings.label}
                </MenuItem>
              )}
              {account.signOut && (
                <MenuItem
                  icon="exit"
                  onSelect={() => {
                    setDrawer(false);
                    account.signOut!();
                  }}
                >
                  Sign out
                </MenuItem>
              )}
            </>
          }
        >
          <span className="dl-avatar" aria-hidden="true">
            {initials(account.name)}
          </span>
          <span>{account.name}</span>
          <Icon name="more" />
        </Menu>
      ) : (
        settings && row(settings)
      )}
    </>
  );
  const sidebarHidden = mode === 'desktop' && hidden;
  const value = useMemo(
    () => ({
      app,
      mode,
      dock,
      sidebarHidden,
      openSidebar: () => (mode === 'desktop' ? setHidden(false) : setDrawer(true)),
      closeSidebar: () => setDrawer(false),
    }),
    [app, mode, dock, sidebarHidden, setHidden]
  );
  return (
    <ShellContext.Provider value={value}>
      <div className="dl-shell">
        {mode === 'desktop' && !hidden && (
          <nav className="dl-sidebar" aria-label={label}>
            {sidebar}
          </nav>
        )}
        <main id={mainId} tabIndex={-1} className={cx('dl-main', mainClassName)}>
          {children}
        </main>
        {mode === 'phone' && (
          <div className="dl-dock">
            {bar && (
              <nav className="dl-phonebar" aria-label={label}>
                {bar.map((item) => (
                  <a
                    key={item.href + item.label}
                    href={item.href}
                    aria-label={iconsOnly ? item.label : undefined}
                    aria-current={item.current ? 'page' : undefined}
                    onClick={follow(item)}
                  >
                    {item.icon && <Icon name={item.icon} />}
                    {!iconsOnly && item.label}
                  </a>
                ))}
                {barEnd && <i />}
                {barEnd}
              </nav>
            )}
            <div className="slot" ref={setDock} />
          </div>
        )}
      </div>
      {mode === 'tablet' && drawer && (
        <Overlay kind="sidebar" label={label} onClose={() => setDrawer(false)}>
          {sidebar}
        </Overlay>
      )}
    </ShellContext.Provider>
  );
}

export function useShell(): ShellValue {
  const value = useContext(ShellContext);
  if (!value) throw new Error('useShell must be used inside Shell');
  return value;
}

/** The round button beside the phone bar. Renders nothing on wider screens. */
export function Fab({
  label,
  icon = 'plus',
  onClick,
}: {
  label: string;
  icon?: IconName;
  onClick: () => void;
}) {
  const { mode, dock } = useShell();
  if (mode !== 'phone' || !dock) return null;
  return createPortal(
    <button type="button" className="dl-fab" aria-label={label} onClick={onClick}>
      <Icon name={icon} />
    </button>,
    dock
  );
}

export interface PageHeadProps {
  title: ReactNode;
  sub?: ReactNode;
  /** A page below another one: the arrow replaces the app icon. */
  back?: { label: string; onClick: () => void };
  /** Right of the title, on its row even on phones. */
  aside?: ReactNode;
  /** Search and main action. */
  children?: ReactNode;
}

/** The button that opens the sidebar on tablets, and brings it back on desktops that hid it; else nothing. For a header of your own. */
export function SidebarButton() {
  const { mode, sidebarHidden, openSidebar } = useShell();
  if (mode !== 'tablet' && !sidebarHidden) return null;
  const label = sidebarHidden ? 'Show sidebar' : 'Open sidebar';
  return (
    <button
      type="button"
      className="dl-iconbtn"
      aria-label={label}
      title={label}
      onClick={openSidebar}
    >
      <Icon name="sidebar-show" />
    </button>
  );
}

/** Page title, after the app icon on phones; on tablets, and on desktops that hid it, a button opens the sidebar. */
export function PageHead({ title, sub, back, aside, children }: PageHeadProps) {
  const { app, mode } = useShell();
  return (
    <header className="dl-pagehead">
      <div className="dl-headrow">
        {!back && <SidebarButton />}
        {mode === 'phone' && !back && <AppIcon app={app} />}
        {back && (
          <button
            type="button"
            className="dl-iconbtn"
            aria-label={back.label}
            onClick={back.onClick}
          >
            <Icon name="back" />
          </button>
        )}
        <div style={{ flex: 1 }}>
          <h1 tabIndex={-1}>{title}</h1>
          {sub && <p>{sub}</p>}
        </div>
        {aside}
      </div>
      {children}
    </header>
  );
}
