import { createContext, Fragment, useContext, useMemo, useState } from 'react';
import type { MouseEvent, ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { APPS } from './icons';
import type { AppId, IconName } from './icons';
import { AppIcon, cx, DESKTOP_QUERY, Icon, Menu, Overlay, TABLET_QUERY, useMedia } from './ui';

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

/** Each app lives at `<sub>.<rest>`, so the address of this one gives the others. */
export function appUrl(
  sub: string,
  location: Pick<Location, 'protocol' | 'host'> = window.location
): string {
  const rest = location.host.split('.').slice(1).join('.');
  return `${location.protocol}//${sub}${rest ? `.${rest}` : ''}/`;
}

/** Desktop: the app name in the sidebar opens a menu. Phone: the app icon opens a sheet. */
export function AppSwitcher({ app, phone }: { app: AppId; phone?: boolean }) {
  const [open, setOpen] = useState(false);
  const name = APPS.find((a) => a.id === app)!.name;
  const links = (role?: 'menuitem') =>
    APPS.map((a) => (
      <a
        key={a.id}
        href={a.id === app ? '/' : appUrl(a.sub)}
        role={role}
        tabIndex={role ? -1 : undefined}
        aria-current={a.id === app ? 'true' : undefined}
      >
        <AppIcon app={a.id} size={32} />
        {a.name}
        {a.id === app && (
          <Icon
            name="check"
            className="end"
            size={20}
            style={{ width: 20, height: 20, marginLeft: 'auto' }}
          />
        )}
      </a>
    ));
  if (!phone) {
    return (
      <Menu
        label={`${name}, switch app`}
        className="dl-appbtn"
        align="start"
        menuClassName="dl-apps"
        items={links('menuitem')}
      >
        <AppIcon app={app} />
        <span>{name}</span>
        <Icon name="updown" size={20} />
      </Menu>
    );
  }
  return (
    <>
      <button
        type="button"
        className="dl-iconbtn"
        aria-label={`${name}, switch app`}
        aria-haspopup="dialog"
        onClick={() => setOpen(true)}
      >
        <AppIcon app={app} />
      </button>
      {open && (
        <Overlay kind="sheet" label="Switch app" onClose={() => setOpen(false)}>
          <nav
            className="dl-menu dl-apps"
            aria-label="Apps"
            style={{ padding: 0, boxShadow: 'none', background: 'none' }}
          >
            {links()}
          </nav>
        </Overlay>
      )}
    </>
  );
}

export interface ShellProps {
  app: AppId;
  /** The sidebar's pages, in order. A `node` is content of your own, such as a tree. */
  nav: (NavItem | { key: string; node: ReactNode })[];
  /** The app's own lists under them ("Your lists"). */
  groups?: { title: string; items: NavItem[]; footer?: ReactNode }[];
  /** Kept at the bottom of the sidebar. */
  settings?: NavItem;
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

/** Sidebar from 1000 px, behind a button from 720 px, floating bar on phones. */
export function Shell(props: ShellProps) {
  const {
    app,
    nav,
    groups = [],
    settings,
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
  const [dock, setDock] = useState<HTMLElement | null>(null);
  if (drawer && mode !== 'tablet') setDrawer(false);

  const follow = (item: NavItem) => (event: MouseEvent) => {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return;
    if (item.onClick || navigate) event.preventDefault();
    setDrawer(false);
    if (item.onClick) item.onClick();
    else navigate?.(item.href);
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
      <AppSwitcher app={app} />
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
      {settings && row(settings)}
    </>
  );
  const value = useMemo(
    () => ({
      app,
      mode,
      dock,
      openSidebar: () => setDrawer(true),
      closeSidebar: () => setDrawer(false),
    }),
    [app, mode, dock]
  );
  return (
    <ShellContext.Provider value={value}>
      <div className="dl-shell">
        {mode === 'desktop' && (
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

/** Page title. On phones the app icon at its left opens the switcher; on tablets a button opens the sidebar. */
export function PageHead({ title, sub, back, aside, children }: PageHeadProps) {
  const { app, mode, openSidebar } = useShell();
  return (
    <header className="dl-pagehead">
      <div className="dl-headrow">
        {mode === 'tablet' && !back && (
          <button
            type="button"
            className="dl-iconbtn"
            aria-label="Open sidebar"
            onClick={openSidebar}
          >
            <Icon name="contents" />
          </button>
        )}
        {mode === 'phone' && !back && <AppSwitcher app={app} phone />}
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
