import type {Module} from '../api/types';

// The modules endpoint returns a forest. Selectors and tables use the
// preorder flattening; parentId and path are filled in when the API omits
// them for nested nodes.
export function flattenModules(tree: Module[]): Module[] {
  const flat: Module[] = [];
  const visit = (nodes: Module[], parentId: string | undefined, parentPath: string) => {
    for (const node of nodes) {
      const path = node.path || `${parentPath}/${node.name}`;
      flat.push({...node, parentId: node.parentId ?? parentId, path});
      visit(node.children ?? [], node.id, path);
    }
  };
  visit(tree, undefined, '');
  return flat;
}

// descendants returns the module and every module below it.
export function descendants(id: string, flat: Module[]): Set<string> {
  const result = new Set([id]);
  let size = 0;
  while (size !== result.size) {
    size = result.size;
    for (const m of flat) if (m.parentId && result.has(m.parentId)) result.add(m.id);
  }
  return result;
}

export function moduleLabel(flat: Module[], id: string | undefined): string {
  if (!id) return '';
  const m = flat.find((x) => x.id === id);
  return m ? m.path || m.name : id;
}
