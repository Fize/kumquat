// Inputs that offer the values already known (cluster labels, taints,
// resource names, cluster names) and fall back to typing only for a value
// not on the list.
import {useState, type ReactNode} from 'react';
import {Popover} from 'radix-ui';
import {useI18n} from '../i18n';
import {Icon} from './Icon';
import {Button, IconButton, Input, Select, type Option} from './primitives';

const CUSTOM = '__custom__';
const splitList = (text: string) => text.split(',').map((s) => s.trim()).filter(Boolean);

export type Choice = string | {value: string; label: ReactNode};
const toOption = (c: Choice): Option => (typeof c === 'string' ? {value: c, label: c} : c);

// ChoiceInput picks one of the known values, or switches to a text field
// for another one. Without known values it is a plain text field.
export function ChoiceInput({
  value,
  onChange,
  choices,
  placeholder,
  disabled,
  'aria-label': label,
}: {
  value: string;
  onChange: (value: string) => void;
  choices: readonly Choice[];
  placeholder?: string;
  disabled?: boolean;
  'aria-label'?: string;
}) {
  const {t} = useI18n();
  const options = choices.map(toOption);
  const known = options.some((o) => o.value === value);
  const [typing, setTyping] = useState(false);
  if (!options.length) {
    return <Input aria-label={label} placeholder={placeholder} value={value} disabled={disabled} onChange={(e) => onChange(e.target.value)} />;
  }
  if (typing || (value !== '' && !known)) {
    return (
      <div className="choice">
        <Input autoFocus={typing} aria-label={label} placeholder={placeholder} value={value} disabled={disabled} onChange={(e) => onChange(e.target.value)} />
        <IconButton
          label={t('Choose from the list')}
          icon="chevronDown"
          disabled={disabled}
          onClick={() => {
            setTyping(false);
            onChange('');
          }}
        />
      </div>
    );
  }
  return (
    <Select
      aria-label={label}
      value={value}
      disabled={disabled}
      placeholder={placeholder ?? t('Select…')}
      onChange={(next) => {
        if (next === CUSTOM) {
          setTyping(true);
          onChange('');
        } else onChange(next);
      }}
      options={[...options, {value: CUSTOM, label: t('Other…')}]}
    />
  );
}

// MultiChoiceInput picks any number of the known values and accepts others
// typed in. Without known values it is a comma separated text field.
export function MultiChoiceInput({
  value,
  onChange,
  choices,
  placeholder,
  disabled,
  'aria-label': label,
}: {
  value: string[];
  onChange: (value: string[]) => void;
  choices: readonly string[];
  placeholder?: string;
  disabled?: boolean;
  'aria-label'?: string;
}) {
  const {t} = useI18n();
  const [other, setOther] = useState('');
  // The typed text keeps a trailing comma or space while the list it
  // stands for is unchanged; a list changed from outside replaces it.
  const [text, setText] = useState(() => value.join(', '));
  if (!choices.length) {
    const shown = splitList(text).join('\n') === value.join('\n') ? text : value.join(', ');
    return (
      <Input
        aria-label={label}
        placeholder={placeholder}
        disabled={disabled}
        value={shown}
        onChange={(e) => {
          setText(e.target.value);
          onChange(splitList(e.target.value));
        }}
      />
    );
  }
  const all = [...choices, ...value.filter((v) => !choices.includes(v))];
  const toggle = (v: string) => onChange(value.includes(v) ? value.filter((x) => x !== v) : [...value, v]);
  const add = () => {
    const v = other.trim();
    if (v && !value.includes(v)) onChange([...value, v]);
    setOther('');
  };
  return (
    <Popover.Root>
      <Popover.Trigger asChild disabled={disabled}>
        <button type="button" className="select-trigger" aria-label={label}>
          <span className={value.length ? 'choice__summary' : 'choice__summary text-secondary'}>{value.length ? value.join(', ') : disabled ? placeholder : t('Select…')}</span>
          <Icon name="chevronDown" />
        </button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content className="popover-content choice__menu" align="start" sideOffset={4}>
          {all.map((v) => (
            <label key={v} className="select-item">
              <input type="checkbox" checked={value.includes(v)} onChange={() => toggle(v)} />
              <span className="mono">{v}</span>
            </label>
          ))}
          <div className="choice">
            <Input
              aria-label={t('Other value')}
              placeholder={t('Other value')}
              value={other}
              onChange={(e) => setOther(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  add();
                }
              }}
            />
            <Button disabled={!other.trim()} onClick={add}>
              {t('Add')}
            </Button>
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}
