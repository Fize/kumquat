import {createContext, useCallback, useContext, useState, type ReactNode} from 'react';
import {Dialog as RDialog, DropdownMenu, Toast as RToast} from 'radix-ui';
import {useI18n} from '../i18n';
import {Icon, type IconName} from './Icon';
import {Button, ErrorMessage, Field, IconButton, Input} from './primitives';

/* Dialog ------------------------------------------------------------------ */

export function Dialog({
  open,
  onOpenChange,
  title,
  description,
  children,
  actions,
  wide,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: ReactNode;
  description?: ReactNode;
  children?: ReactNode;
  actions?: ReactNode;
  // wide dialogs hold a grid or table instead of a few fields.
  wide?: boolean;
}) {
  return (
    <RDialog.Root open={open} onOpenChange={onOpenChange}>
      <RDialog.Portal>
        <RDialog.Overlay className="overlay" />
        <RDialog.Content className={`dialog ${wide ? 'dialog--wide' : ''}`}>
          <RDialog.Title className="dialog__title">{title}</RDialog.Title>
          {description ? (
            <RDialog.Description className="text-secondary">{description}</RDialog.Description>
          ) : (
            <RDialog.Description className="visually-hidden">{title}</RDialog.Description>
          )}
          {children}
          {actions && <div className="dialog__actions">{actions}</div>}
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  );
}

export function Drawer({
  open,
  onOpenChange,
  title,
  children,
  footer,
  wide,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  // wide fits content that needs room to read, such as logs.
  wide?: boolean;
}) {
  const {t} = useI18n();
  return (
    <RDialog.Root open={open} onOpenChange={onOpenChange}>
      <RDialog.Portal>
        <RDialog.Overlay className="overlay" />
        <RDialog.Content className={wide ? 'drawer drawer--wide' : 'drawer'}>
          <header className="drawer__header">
            <RDialog.Title className="dialog__title">{title}</RDialog.Title>
            <RDialog.Description className="visually-hidden">{title}</RDialog.Description>
            <RDialog.Close asChild>
              <IconButton label={t('Close')} icon="close" />
            </RDialog.Close>
          </header>
          <div className="drawer__body">{children}</div>
          {footer && <footer className="drawer__footer">{footer}</footer>}
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  );
}

// ConfirmDelete requires typing the resource name before the destructive
// action is enabled.
export function ConfirmDelete({
  open,
  onOpenChange,
  name,
  description,
  onConfirm,
  pending,
  error,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  name: string;
  description?: ReactNode;
  onConfirm: () => void;
  pending?: boolean;
  error?: unknown;
}) {
  const {t} = useI18n();
  const [typed, setTyped] = useState('');
  const close = (next: boolean) => {
    if (pending) return;
    if (!next) setTyped('');
    onOpenChange(next);
  };
  return (
    <Dialog
      open={open}
      onOpenChange={close}
      title={t('Delete {name}?', {name})}
      description={description ?? t('This action cannot be undone.')}
      actions={
        <>
          <Button onClick={() => close(false)} disabled={pending}>
            {t('Cancel')}
          </Button>
          <Button variant="danger" icon="trash" disabled={typed !== name || pending} onClick={onConfirm}>
            {pending ? t('Deleting…') : t('Delete')}
          </Button>
        </>
      }
    >
      <Field label={t('Type {name} to confirm', {name})}>
        <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" />
      </Field>
      <ErrorMessage error={error} />
    </Dialog>
  );
}

/* Menu -------------------------------------------------------------------- */

export interface MenuAction {
  label: string;
  icon?: IconName;
  onSelect: () => void;
  danger?: boolean;
  disabled?: boolean;
  hidden?: boolean;
}

export function ActionsMenu({label, actions}: {label: string; actions: MenuAction[]}) {
  const visible = actions.filter((a) => !a.hidden);
  if (visible.length === 0) return null;
  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild>
        <Button variant="subtle" className="btn--icon" aria-label={label} onClick={(e) => e.stopPropagation()}>
          <Icon name="more" />
        </Button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content className="menu-content" align="end" sideOffset={4} onClick={(e) => e.stopPropagation()}>
          {visible.map((a) => (
            <DropdownMenu.Item
              key={a.label}
              className={`menu-item ${a.danger ? 'menu-item--danger' : ''}`}
              disabled={a.disabled}
              onSelect={a.onSelect}
            >
              {a.icon && <Icon name={a.icon} />}
              {a.label}
            </DropdownMenu.Item>
          ))}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}

/* Toast ------------------------------------------------------------------- */

interface ToastItem {
  id: number;
  tone: 'info' | 'success' | 'danger';
  title: string;
  body?: ReactNode;
}

const ToastContext = createContext<(toast: Omit<ToastItem, 'id'>) => void>(() => undefined);

export function ToastProvider({children}: {children: ReactNode}) {
  const {t} = useI18n();
  const [items, setItems] = useState<ToastItem[]>([]);
  const notify = useCallback((toast: Omit<ToastItem, 'id'>) => {
    setItems((list) => [...list.slice(-4), {...toast, id: Date.now() + Math.random()}]);
  }, []);
  return (
    <ToastContext.Provider value={notify}>
      <RToast.Provider swipeDirection="right" duration={6000}>
        {children}
        {items.map((item) => (
          <RToast.Root
            key={item.id}
            className={`toast ${item.tone === 'info' ? '' : `toast--${item.tone}`}`}
            onOpenChange={(open) => !open && setItems((list) => list.filter((x) => x.id !== item.id))}
          >
            <Icon name={item.tone === 'danger' ? 'error' : item.tone === 'success' ? 'success' : 'info'} />
            <div className="grow stack stack--s">
              <RToast.Title className="toast__title">{item.title}</RToast.Title>
              {item.body && <RToast.Description asChild><div>{item.body}</div></RToast.Description>}
            </div>
            <RToast.Close asChild>
              <IconButton label={t('Close')} icon="close" />
            </RToast.Close>
          </RToast.Root>
        ))}
        <RToast.Viewport className="toast-viewport" />
      </RToast.Provider>
    </ToastContext.Provider>
  );
}

export const useToast = () => useContext(ToastContext);
