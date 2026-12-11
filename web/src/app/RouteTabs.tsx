import {NavLink} from 'react-router-dom';

// RouteTabs are tabs whose pages have their own address, so a tab can be
// linked to and the back button moves between them.
export function RouteTabs({label, items}: {label: string; items: {to: string; label: string; active: boolean}[]}) {
  if (items.length < 2) return null;
  return (
    <nav className="tabs__list" aria-label={label}>
      {items.map((item) => (
        <NavLink key={item.to} to={item.to} end className="tabs__trigger tabs__link" data-state={item.active ? 'active' : 'inactive'}>
          {item.label}
        </NavLink>
      ))}
    </nav>
  );
}
