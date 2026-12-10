import {
  cloneElement,
  forwardRef,
  isValidElement,
  useId,
  useState,
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type ReactElement,
  type ReactNode,
  type TextareaHTMLAttributes,
} from 'react';
import {Select as RSelect, Switch as RSwitch, Tooltip as RTooltip} from 'radix-ui';
import {useI18n} from '../i18n';
import {RequestError} from '../api/client';
import {Icon, type IconName} from './Icon';
import {statusStyle, type StatusKind, type Tone} from './status';

/* Button ------------------------------------------------------------------ */

type ButtonVariant = 'default' | 'primary' | 'subtle' | 'danger';

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: 'normal' | 'large';
  icon?: IconName;
  block?: boolean;
}

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  {variant = 'default', size = 'normal', icon, block, className = '', children, type = 'button', ...rest},
  ref,
) {
  const classes = [
    'btn',
    variant !== 'default' && `btn--${variant}`,
    size === 'large' && 'btn--large',
    block && 'btn--block',
    className,
  ]
    .filter(Boolean)
    .join(' ');
  return (
    <button ref={ref} type={type} className={classes} {...rest}>
      {icon && <Icon name={icon} />}
      {children}
    </button>
  );
});

// IconButton always has an accessible name and a tooltip with the same text.
export const IconButton = forwardRef<HTMLButtonElement, Omit<ButtonProps, 'children'> & {label: string; icon: IconName}>(
  function IconButton({label, icon, variant = 'subtle', ...rest}, ref) {
    return (
      <Tooltip content={label}>
        <Button ref={ref} variant={variant} className="btn--icon" aria-label={label} {...rest}>
          <Icon name={icon} />
        </Button>
      </Tooltip>
    );
  },
);

/* Tooltip ----------------------------------------------------------------- */

export function Tooltip({content, children}: {content: ReactNode; children: ReactElement}) {
  return (
    <RTooltip.Root delayDuration={400}>
      <RTooltip.Trigger asChild>{children}</RTooltip.Trigger>
      <RTooltip.Portal>
        <RTooltip.Content className="tooltip" sideOffset={4}>
          {content}
        </RTooltip.Content>
      </RTooltip.Portal>
    </RTooltip.Root>
  );
}

/* Field ------------------------------------------------------------------- */

// Field renders label, hint and error around one control and wires their
// ids into the control's aria attributes.
export function Field({
  label,
  hint,
  error,
  required,
  children,
  className = '',
}: {
  label: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
  required?: boolean;
  children: ReactElement;
  className?: string;
}) {
  const id = useId();
  const hintId = hint ? `${id}-hint` : undefined;
  const errorId = error ? `${id}-error` : undefined;
  const control = isValidElement(children)
    ? cloneElement(children as ReactElement<Record<string, unknown>>, {
        id,
        'aria-describedby': [hintId, errorId].filter(Boolean).join(' ') || undefined,
        'aria-invalid': error ? true : undefined,
        'aria-required': required || undefined,
      })
    : children;
  return (
    <div className={`field ${className}`}>
      <label className="field__label" htmlFor={id}>
        {label}
        {required && (
          <span className="field__required" aria-hidden="true">
            *
          </span>
        )}
      </label>
      {control}
      {hint && (
        <span id={hintId} className="field__hint">
          {hint}
        </span>
      )}
      {error && (
        <span id={errorId} className="field__error" role="alert">
          {error}
        </span>
      )}
    </div>
  );
}

export const Input = forwardRef<HTMLInputElement, InputHTMLAttributes<HTMLInputElement>>(function Input(
  {className = '', ...rest},
  ref,
) {
  return <input ref={ref} className={`input ${className}`} {...rest} />;
});

export const Textarea = forwardRef<HTMLTextAreaElement, TextareaHTMLAttributes<HTMLTextAreaElement> & {code?: boolean}>(
  function Textarea({className = '', code, ...rest}, ref) {
    return <textarea ref={ref} className={`textarea ${code ? 'textarea--code' : ''} ${className}`} {...rest} />;
  },
);

// NumberInput edits an optional integer; an empty field means "unset".
export function NumberInput({
  value,
  onChange,
  min,
  ...rest
}: Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange' | 'type'> & {
  value: number | undefined;
  onChange: (value: number | undefined) => void;
  min?: number;
}) {
  return (
    <Input
      {...rest}
      type="number"
      inputMode="numeric"
      min={min}
      step={1}
      value={value ?? ''}
      onChange={(e) => onChange(e.target.value === '' ? undefined : Number(e.target.value))}
    />
  );
}

/* Select ------------------------------------------------------------------ */

const NONE = '__none__';

export interface Option {
  value: string;
  label: ReactNode;
  disabled?: boolean;
}

// Select wraps Radix Select. Radix forbids empty item values, so the empty
// string is mapped to an internal sentinel and back. Without an empty
// option, "" is passed through to show the placeholder: undefined would make
// the select uncontrolled and keep showing the option picked before.
export const Select = forwardRef<
  HTMLButtonElement,
  {
    value: string;
    onChange: (value: string) => void;
    options: Option[];
    placeholder?: string;
    disabled?: boolean;
    id?: string;
    'aria-label'?: string;
    'aria-describedby'?: string;
    'aria-invalid'?: boolean;
    'aria-required'?: boolean;
  }
>(function Select({value, onChange, options, placeholder, disabled, ...aria}, ref) {
  return (
    <RSelect.Root
      value={value === '' && options.some((o) => o.value === '') ? NONE : value}
      onValueChange={(v) => onChange(v === NONE ? '' : v)}
      disabled={disabled}
    >
      <RSelect.Trigger ref={ref} className="select-trigger" {...aria}>
        <RSelect.Value placeholder={placeholder} />
        <RSelect.Icon>
          <Icon name="chevronDown" />
        </RSelect.Icon>
      </RSelect.Trigger>
      <RSelect.Portal>
        <RSelect.Content className="select-content" position="popper" sideOffset={4}>
          <RSelect.Viewport>
            {options.map((o) => (
              <RSelect.Item key={o.value || NONE} value={o.value || NONE} disabled={o.disabled} className="select-item">
                <RSelect.ItemText>{o.label}</RSelect.ItemText>
              </RSelect.Item>
            ))}
          </RSelect.Viewport>
        </RSelect.Content>
      </RSelect.Portal>
    </RSelect.Root>
  );
});

/* Switch ------------------------------------------------------------------ */

export function Switch({
  checked,
  onChange,
  label,
  disabled,
}: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label: string;
  disabled?: boolean;
}) {
  return (
    <RSwitch.Root className="switch" checked={checked} onCheckedChange={onChange} disabled={disabled} aria-label={label}>
      <RSwitch.Thumb className="switch__thumb" />
    </RSwitch.Root>
  );
}

/* Card -------------------------------------------------------------------- */

export function Card({
  title,
  actions,
  children,
  flush,
  id,
  className = '',
}: {
  title?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  flush?: boolean;
  id?: string;
  className?: string;
}) {
  return (
    <section className={`card ${className}`} id={id} aria-label={typeof title === 'string' ? title : undefined}>
      {(title || actions) && (
        <header className="card__header">
          {title && <h2 className="card__title">{title}</h2>}
          {actions && <div className="row">{actions}</div>}
        </header>
      )}
      <div className={flush ? 'card__body--flush' : 'card__body'}>{children}</div>
    </section>
  );
}

export function Stat({label, value, hint}: {label: ReactNode; value: ReactNode; hint?: ReactNode}) {
  return (
    <div className="card stat">
      <span className="stat__label">{label}</span>
      <span className="stat__value">{value}</span>
      {hint && <span className="text-small text-secondary">{hint}</span>}
    </div>
  );
}

/* Badges ------------------------------------------------------------------ */

export function Badge({tone = 'neutral', icon, children}: {tone?: Tone; icon?: IconName; children: ReactNode}) {
  return (
    <span className={`badge ${tone === 'neutral' ? '' : `badge--${tone}`}`}>
      {icon && <Icon name={icon} />}
      {children}
    </span>
  );
}

export function StatusBadge({kind, value}: {kind: StatusKind; value: string | undefined | null}) {
  const {t} = useI18n();
  const style = statusStyle(kind, value);
  if (!style) return <span className="text-secondary">—</span>;
  return (
    <Badge tone={style.tone} icon={style.icon}>
      {style.label ? t(style.label) : value}
    </Badge>
  );
}

// PhaseBadge shows a resource's main status. The reason and message the API
// derived it from appear on hover and focus, so a badge always explains
// itself.
export function PhaseBadge({status}: {status: {phase: string; reason?: string; message?: string} | undefined}) {
  const {t} = useI18n();
  const style = statusStyle('phase', status?.phase);
  if (!status || !style) return <span className="text-secondary">—</span>;
  const badge = (
    <Badge tone={style.tone} icon={style.icon}>
      {style.label ? t(style.label) : status.phase}
    </Badge>
  );
  if (!status.reason && !status.message) return badge;
  return (
    <Tooltip
      content={
        <span className="stack stack--s">
          {status.reason && <strong>{status.reason}</strong>}
          {status.message && <span>{status.message}</span>}
        </span>
      }
    >
      <span tabIndex={0} className="badge-trigger">
        {badge}
      </span>
    </Tooltip>
  );
}

// Tag shows a neutral attribute of an object (source, connection mode,
// workload kind); attributes never take status colours.
export function Tag({children, title}: {children: ReactNode; title?: string}) {
  return (
    <span className="badge" title={title}>
      {children}
    </span>
  );
}

/* Message bar ------------------------------------------------------------- */

export function Message({
  tone = 'info',
  title,
  children,
  actions,
}: {
  tone?: 'info' | 'success' | 'warning' | 'danger';
  title?: ReactNode;
  children?: ReactNode;
  actions?: ReactNode;
}) {
  const icon: IconName = tone === 'danger' ? 'error' : tone === 'warning' ? 'warning' : tone === 'success' ? 'success' : 'info';
  return (
    <div className={`message ${tone === 'info' ? '' : `message--${tone}`}`} role={tone === 'danger' ? 'alert' : 'status'}>
      <Icon name={icon} />
      <div className="message__body">
        {title && <span className="message__title">{title}</span>}
        {children}
      </div>
      {actions && <div className="row">{actions}</div>}
    </div>
  );
}

export function ErrorMessage({error, onRetry}: {error: unknown; onRetry?: () => void}) {
  const {t} = useI18n();
  if (!error) return null;
  const status = error instanceof RequestError ? error.status : undefined;
  const title =
    status === 403
      ? t('You do not have permission for this action.')
      : status === 404
        ? t('The resource was not found.')
        : status === 409
          ? t('The request conflicts with the current state.')
          : t('Request failed');
  // Retrying a refusal or a missing resource cannot succeed, and the server's wording only repeats the title.
  const final = onRetry !== undefined && (status === 403 || status === 404);
  return (
    <Message
      tone="danger"
      title={title}
      actions={
        !final && onRetry && (
          <Button icon="refresh" onClick={onRetry}>
            {t('Retry')}
          </Button>
        )
      }
    >
      {error instanceof Error && !final && <span>{error.message}</span>}
    </Message>
  );
}

/* Identity ---------------------------------------------------------------- */

export function CopyId({value}: {value: string}) {
  const {t} = useI18n();
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } catch {
      // Clipboard access can be denied; the ID stays selectable.
    }
  };
  return (
    <span className="copy-id">
      <code title={value}>{value}</code>
      <IconButton label={copied ? t('Copied') : t('Copy ID')} icon={copied ? 'check' : 'copy'} onClick={copy} />
    </span>
  );
}

/* Page header ------------------------------------------------------------- */

export function PageHeader({
  title,
  description,
  actions,
  breadcrumb,
}: {
  title: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  breadcrumb?: ReactNode;
}) {
  return (
    <header className="page-header">
      <div className="grow">
        {breadcrumb && <nav className="breadcrumb">{breadcrumb}</nav>}
        <h1 className="page-header__title">{title}</h1>
        {description && <p className="page-header__description">{description}</p>}
      </div>
      {actions && <div className="page-header__actions">{actions}</div>}
    </header>
  );
}
