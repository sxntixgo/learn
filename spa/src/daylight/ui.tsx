import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import type { KeyboardEvent, ReactNode, SVGProps } from 'react';
import { createPortal } from 'react-dom';
import { APPS, ICONS } from './icons';
import type { AppId, IconName } from './icons';

export type { AppId, IconName } from './icons';

/** Phone below 720 px; from 1000 px the sidebar stays open. */
export const TABLET_QUERY = '(min-width: 720px)';
export const DESKTOP_QUERY = '(min-width: 1000px)';

const media = (query: string) =>
  typeof window.matchMedia === 'function' ? window.matchMedia(query) : null;

export function useMedia(query: string): boolean {
  const subscribe = useCallback(
    (notify: () => void) => {
      const list = media(query);
      list?.addEventListener?.('change', notify);
      return () => list?.removeEventListener?.('change', notify);
    },
    [query]
  );
  return useSyncExternalStore(subscribe, () => media(query)?.matches ?? true);
}

export const cx = (...names: (string | false | null | undefined)[]) =>
  names.filter(Boolean).join(' ');

export function Icon({
  name,
  size,
  className,
  ...rest
}: { name: IconName; size?: number } & SVGProps<SVGSVGElement>) {
  return (
    <svg
      viewBox="0 0 24 24"
      aria-hidden="true"
      className={cx('dl-icon', className)}
      style={size ? { width: size, height: size } : undefined}
      {...rest}
      dangerouslySetInnerHTML={{ __html: ICONS[name] }}
    />
  );
}

export function AppIcon({ app, size = 36 }: { app: AppId; size?: number }) {
  const mark = APPS.find((a) => a.id === app)!.mark;
  return (
    <svg className="dl-appicon" width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
      <rect width="24" height="24" rx="7" style={{ fill: `var(--${app}-accent-icon)` }} />
      <g
        fill="none"
        stroke="#FFFFFF"
        strokeWidth="2.1"
        strokeLinecap="round"
        strokeLinejoin="round"
        dangerouslySetInnerHTML={{ __html: mark }}
      />
    </svg>
  );
}

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

export interface OverlayProps {
  /** `page` is the side panel as a full page, for phones. */
  kind: 'dialog' | 'panel' | 'sheet' | 'sidebar' | 'page';
  label?: string;
  labelledBy?: string;
  onClose: () => void;
  children: ReactNode;
  className?: string;
  role?: 'dialog' | 'alertdialog';
  /** Clicks on the scrim close it (default true). */
  dismissable?: boolean;
  width?: number;
}

const BOX = {
  dialog: 'dl-dialog',
  panel: 'dl-panel',
  sheet: 'dl-sheet',
  sidebar: 'dl-sidebar',
  page: 'dl-panel',
} as const;

/**
 * Everything that opens over the page: dialog, side panel, bottom sheet, sidebar on tablets. Focus moves in
 * (to `[data-autofocus]`, else the box), stays in, and goes back to the opener. Escape and the scrim close it.
 */
export function Overlay({
  kind,
  label,
  labelledBy,
  onClose,
  children,
  className,
  role = 'dialog',
  dismissable = true,
  width,
}: OverlayProps) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const opener = document.activeElement as HTMLElement | null;
    const node = box.current;
    if (node && !node.contains(document.activeElement))
      (node.querySelector<HTMLElement>('[data-autofocus]') ?? node).focus();
    const before = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    return () => {
      document.body.style.overflow = before;
      if (opener?.isConnected) opener.focus();
    };
  }, []);
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key === 'Escape') {
      event.stopPropagation();
      onClose();
      return;
    }
    if (event.key !== 'Tab' || !box.current) return;
    const items = [...box.current.querySelectorAll<HTMLElement>(FOCUSABLE)];
    const first = items[0];
    const last = items[items.length - 1];
    if (!first || !last) return event.preventDefault();
    const at = document.activeElement;
    if (event.shiftKey && (at === first || at === box.current)) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && at === last) {
      event.preventDefault();
      first.focus();
    }
  };
  return createPortal(
    <div
      className={`dl-overlay is-${kind}`}
      data-scrim
      onClick={(e) => dismissable && e.target === e.currentTarget && onClose()}
    >
      <div
        ref={box}
        role={role}
        aria-modal="true"
        aria-label={label}
        aria-labelledby={labelledBy}
        tabIndex={-1}
        onKeyDown={onKeyDown}
        className={cx(BOX[kind], className)}
        style={width ? { width: `min(${width}px, 100%)` } : undefined}
      >
        {children}
      </div>
    </div>,
    document.body
  );
}

export interface ConfirmProps {
  title: string;
  children?: ReactNode;
  /** Verb and object: "Delete list". */
  confirm: string;
  cancel?: string;
  danger?: boolean;
  busy?: boolean;
  disabled?: boolean;
  error?: string | null;
  onConfirm: () => void;
  onClose: () => void;
}

/** Asks before something that can't be undone. Cancel has the focus. */
export function ConfirmDialog({
  title,
  children,
  confirm,
  cancel = 'Cancel',
  danger = true,
  busy,
  disabled,
  error,
  onConfirm,
  onClose,
}: ConfirmProps) {
  const id = useId();
  return (
    <Overlay kind="dialog" role="alertdialog" labelledBy={id} onClose={onClose}>
      <h2 id={id}>{title}</h2>
      {typeof children === 'string' ? <p>{children}</p> : children}
      {error && <ErrorText>{error}</ErrorText>}
      <div className="dl-actions">
        <button type="button" className="dl-btn" data-autofocus onClick={onClose}>
          {cancel}
        </button>
        <button
          type="button"
          className={cx('dl-btn', danger ? 'is-danger' : 'is-primary')}
          disabled={busy || disabled}
          onClick={onConfirm}
        >
          {confirm}
        </button>
      </div>
    </Overlay>
  );
}

export interface MenuProps {
  /** Accessible name of the button (and of the menu). */
  label: string;
  /** What the button shows; an icon button with "more" by default. */
  children?: ReactNode;
  className?: string;
  align?: 'start' | 'end';
  menuClassName?: string;
  title?: string;
  disabled?: boolean;
  items: ReactNode;
}

/** A button that opens a menu. Arrow keys, Home and End move; Escape, a choice or a click outside closes. */
export function Menu({
  label,
  children,
  className = 'dl-iconbtn',
  align = 'end',
  menuClassName,
  items,
  title,
  disabled,
}: MenuProps) {
  const [open, setOpen] = useState(false);
  /** The menu goes inside the dialog its button is in: the rest of the page is hidden from screen readers. */
  const [host, setHost] = useState<Element>(document.body);
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const [at, setAt] = useState<{ left: number; top: number }>();
  const show = () => {
    setHost(trigger.current?.closest('[role="dialog"]') ?? document.body);
    setOpen(true);
  };
  const close = (refocus = true) => {
    setOpen(false);
    if (refocus) trigger.current?.focus();
  };
  useLayoutEffect(() => {
    if (!open || !trigger.current || !menu.current) return;
    const t = trigger.current.getBoundingClientRect();
    const m = menu.current.getBoundingClientRect();
    const left = align === 'end' ? t.right - m.width : t.left;
    const below = t.bottom + 6;
    const top =
      below + m.height > window.innerHeight - 12 && t.top - m.height - 6 > 12
        ? t.top - m.height - 6
        : below;
    setAt({
      left: Math.max(12, Math.min(left, window.innerWidth - m.width - 12)),
      top: Math.max(12, Math.min(top, window.innerHeight - m.height - 12)),
    });
  }, [open, align]);
  useEffect(() => {
    if (!open) return;
    const options = menu.current?.querySelectorAll<HTMLElement>(ITEM);
    (
      menu.current?.querySelector<HTMLElement>('[aria-checked="true"], [aria-current="true"]') ??
      options?.[0]
    )?.focus({ preventScroll: true });
    const top = trigger.current?.getBoundingClientRect().top;
    const outside = (event: Event) => {
      const node = event.target as Node;
      if (!menu.current?.contains(node) && !trigger.current?.contains(node)) setOpen(false);
    };
    const resized = () => setOpen(false);
    // Only when the button itself moved: scrolling elsewhere, or a late event from before, keeps it open.
    const scrolled = () => {
      if (Math.abs((trigger.current?.getBoundingClientRect().top ?? 0) - (top ?? 0)) > 1)
        setOpen(false);
    };
    document.addEventListener('mousedown', outside);
    window.addEventListener('resize', resized);
    document.addEventListener('scroll', scrolled, true);
    return () => {
      document.removeEventListener('mousedown', outside);
      window.removeEventListener('resize', resized);
      document.removeEventListener('scroll', scrolled, true);
    };
  }, [open]);
  const keys = (event: KeyboardEvent) => {
    event.stopPropagation(); // the menu is a portal: its keys must not reach the card or board it belongs to
    if (event.key === 'Escape') return close();
    if (event.key === 'Tab') return setOpen(false);
    const list = [...(menu.current?.querySelectorAll<HTMLElement>(ITEM) ?? [])];
    const i = list.indexOf(document.activeElement as HTMLElement);
    const next = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: list.length - 1 }[event.key];
    if (next === undefined || !list.length) return;
    event.preventDefault();
    list[(next + list.length) % list.length]?.focus();
  };
  return (
    <>
      <button
        ref={trigger}
        type="button"
        className={className}
        aria-label={label}
        title={title}
        disabled={disabled}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={(e) => {
          e.stopPropagation();
          if (open) setOpen(false);
          else show();
        }}
        onKeyDown={(e) => {
          // Tab goes on to a dialog's focus trap (the sidebar drawer); the other keys stay with the menu.
          if (e.key !== 'Tab') e.stopPropagation();
          if (e.key === 'ArrowDown' && !open) {
            e.preventDefault();
            show();
          }
        }}
        onPointerDown={(e) => e.stopPropagation()}
      >
        {children ?? <Icon name="more" />}
      </button>
      {open &&
        createPortal(
          <div
            ref={menu}
            role="menu"
            aria-label={label}
            className={cx('dl-menu is-floating', menuClassName)}
            style={at ?? { left: 0, top: 0, visibility: 'hidden' }}
            onKeyDown={keys}
            onPointerDown={(e) => e.stopPropagation()}
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation();
              if ((e.target as HTMLElement).closest(ITEM)) close();
            }}
          >
            {items}
          </div>,
          host
        )}
    </>
  );
}
const ITEM = '[role^="menuitem"]:not(:disabled)';

export function MenuItem(props: {
  icon?: IconName;
  children: ReactNode;
  onSelect: () => void;
  danger?: boolean;
  checked?: boolean;
  disabled?: boolean;
  end?: ReactNode;
  toggle?: boolean;
}) {
  const { icon, children, onSelect, danger, checked, disabled, end, toggle } = props;
  return (
    <button
      type="button"
      role={checked === undefined ? 'menuitem' : toggle ? 'menuitemcheckbox' : 'menuitemradio'}
      aria-checked={checked}
      tabIndex={-1}
      disabled={disabled}
      className={danger ? 'is-danger' : undefined}
      onClick={onSelect}
    >
      {icon && <Icon name={icon} />}
      <span>{children}</span>
      {checked && !end && <Icon name="check" className="end" size={20} />}
      {end != null && (
        <span className="end dl-muted" aria-hidden="true">
          {end}
        </span>
      )}
    </button>
  );
}

export interface SegProps<T extends string> {
  label: string;
  value: T | undefined;
  options: readonly { value: T; label: string; disabled?: boolean }[];
  onChange: (value: T) => void;
  large?: boolean;
  className?: string;
}

/** Boxed choices, one at a time. */
export function Seg<T extends string>({
  label,
  value,
  options,
  onChange,
  large,
  className,
}: SegProps<T>) {
  return (
    <div role="group" aria-label={label} className={cx('dl-seg', large && 'is-large', className)}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={o.value === value}
          disabled={o.disabled}
          onClick={() => onChange(o.value)}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function Tabs<T extends string>({ label, value, options, onChange }: SegProps<T>) {
  const keys = (event: KeyboardEvent<HTMLDivElement>) => {
    const step = { ArrowRight: 1, ArrowLeft: -1 }[event.key];
    if (!step) return;
    event.preventDefault();
    const i = options.findIndex((o) => o.value === value);
    const next = (i + step + options.length) % options.length;
    onChange(options[next]!.value);
    (event.currentTarget.children[next] as HTMLElement).focus();
  };
  return (
    <div
      role="tablist"
      aria-label={label}
      className="dl-tabs"
      style={{ alignSelf: 'flex-start' }}
      onKeyDown={keys}
    >
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="tab"
          aria-selected={o.value === value}
          tabIndex={o.value === value ? 0 : -1}
          onClick={() => onChange(o.value)}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function Empty({
  icon,
  title,
  children,
  action,
}: {
  icon?: IconName;
  title: string;
  children?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div className="dl-empty">
      {icon && <Icon name={icon} />}
      <h2>{title}</h2>
      {children && <p>{children}</p>}
      {action}
    </div>
  );
}

/** A box with an icon: error, warning, done, or plain. Errors are announced. */
export function Note({
  tone,
  children,
  action,
  role,
}: {
  tone?: 'err' | 'warn' | 'ok';
  children: ReactNode;
  action?: ReactNode;
  role?: string;
}) {
  return (
    <div
      className={cx('dl-note', tone && `is-${tone}`)}
      role={role ?? (tone === 'err' ? 'alert' : undefined)}
    >
      {tone && <Icon name={tone === 'ok' ? 'check' : 'warn'} />}
      <div className="grow">{children}</div>
      {action}
    </div>
  );
}

/** An error under a field or a form: normal text, red triangle. */
export function ErrorText({
  children,
  id,
  role = 'alert',
}: {
  children: ReactNode;
  id?: string;
  role?: string;
}) {
  return (
    <span className="dl-hint is-error" id={id} role={role}>
      <Icon name="warn" />
      <span>{children}</span>
    </span>
  );
}

/** Gray shapes in the size of the rows to come, with "Loading" for screen readers. */
export function Loading({
  rows = 4,
  height = 40,
  label = 'Loading…',
}: {
  rows?: number;
  height?: number;
  label?: string;
}) {
  return (
    <div role="status" aria-live="polite" style={{ display: 'grid', gap: 14, padding: '8px 0' }}>
      <span className="dl-sr">{label}</span>
      {Array.from({ length: rows }, (_, i) => (
        <div
          key={i}
          className="dl-skel"
          style={{ height, width: `${[100, 86, 94, 72][i % 4]}%` }}
        />
      ))}
    </div>
  );
}
