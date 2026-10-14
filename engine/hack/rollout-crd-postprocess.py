#!/usr/bin/env python3
"""Complete controller-gen's unsupported IntOrString/union OpenAPI constraints.

No CEL or array-size restriction is introduced. Fail closed if the generated
schema shape changes, rather than accidentally editing a different field.
"""
import sys
from pathlib import Path


def block(lines, start, end, name):
    matches = [i for i in range(start, end) if lines[i].strip() == name + ':']
    if len(matches) != 1:
        raise ValueError('expected exactly one schema node: ' + name)
    first = matches[0]
    indent = len(lines[first]) - len(lines[first].lstrip())
    last = first + 1
    while last < end and (not lines[last].strip() or len(lines[last]) - len(lines[last].lstrip()) > indent):
        last += 1
    return first, last, indent


def complete(path):
    original = path.read_text()
    lines = original.splitlines(keepends=True)
    start, end, _ = block(lines, 0, len(lines), 'rolloutStrategy')
    start, end, _ = block(lines, start + 1, end, 'canary')
    r, re, ri = block(lines, start + 1, end, 'replicas')
    if not any(line.strip() == 'x-kubernetes-int-or-string: true' for line in lines[r:re]):
        raise ValueError('replicas must retain IntOrString schema')
    expected = ' ' * (ri + 2) + 'minimum: 1\n'
    minima = [line for line in lines[r:re] if line.strip().startswith('minimum:')]
    if minima and minima != [expected]:
        raise ValueError('unexpected replicas minimum')
    if not minima:
        lines.insert(r + 1, expected)
    # Recompute bounds after insertion.
    start, end, _ = block(lines, 0, len(lines), 'rolloutStrategy')
    start, end, _ = block(lines, start + 1, end, 'canary')
    p, pe, pi = block(lines, start + 1, end, 'pause')
    for name in ('manual', 'durationSeconds'):
        block(lines, p + 1, pe, name)
    constraint = [' ' * (pi + 2) + line + '\n' for line in
                  ('oneOf:', '- required: [manual]', '- required: [durationSeconds]')]
    existing = [i for i in range(p + 1, pe) if lines[i].strip() == 'oneOf:']
    if existing:
        i = existing[0]
        if len(existing) != 1 or lines[i:i + 3] != constraint:
            raise ValueError('unexpected pause union constraint')
    else:
        lines[p + 1:p + 1] = constraint
    result = ''.join(lines)
    if result != original:
        path.write_text(result)


if __name__ == '__main__':
    complete(Path(sys.argv[1] if len(sys.argv) > 1 else
                  'config/crd/bases/apps.kumquat.io_applications.yaml'))
