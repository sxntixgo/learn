import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { Icon } from '../daylight/ui';

interface ToastItem {
  id: number;
  message: string;
  tone: 'info' | 'error';
  action?: { label: string; onClick: () => void };
}
type Show = (message: string, options?: Partial<Pick<ToastItem, 'tone' | 'action'>>) => void;

const ToastContext = createContext<Show>(() => {});
export const useToast = () => useContext(ToastContext);

let nextId = 1;

function ToastView({ item, onDismiss }: { item: ToastItem; onDismiss: (id: number) => void }) {
  // The timer stops while the message is hovered or focused.
  const [paused, setPaused] = useState(false);
  useEffect(() => {
    if (paused) return;
    const timer = setTimeout(() => onDismiss(item.id), 5000);
    return () => clearTimeout(timer);
  }, [item.id, onDismiss, paused]);
  return (
    <div
      role={item.tone === 'error' ? 'alert' : 'status'}
      className="dl-toast"
      onMouseEnter={() => setPaused(true)}
      onMouseLeave={() => setPaused(false)}
      onFocus={() => setPaused(true)}
      onBlur={() => setPaused(false)}
    >
      {item.tone === 'error' && <Icon name="warn" style={{ color: 'var(--error)' }} />}
      <span style={{ flex: 1 }}>{item.message}</span>
      {item.action && (
        <button
          type="button"
          className="dl-btn is-quiet"
          onClick={() => {
            item.action?.onClick();
            onDismiss(item.id);
          }}
        >
          {item.action.label}
        </button>
      )}
      <button
        type="button"
        className="dl-iconbtn"
        aria-label="Dismiss"
        onClick={() => onDismiss(item.id)}
      >
        <Icon name="close" size={20} />
      </button>
    </div>
  );
}

/** Short messages at the bottom of the page. */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const dismiss = useCallback(
    (id: number) => setItems((all) => all.filter((t) => t.id !== id)),
    []
  );
  const show = useCallback<Show>(
    (message, { tone = 'info', action } = {}) =>
      setItems((all) => [...all.slice(-2), { id: nextId++, message, tone, action }]),
    []
  );
  return (
    <ToastContext.Provider value={show}>
      {children}
      {createPortal(
        <div className="dl-toasts">
          {items.map((item) => (
            <ToastView key={item.id} item={item} onDismiss={dismiss} />
          ))}
        </div>,
        document.body
      )}
    </ToastContext.Provider>
  );
}
