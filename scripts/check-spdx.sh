#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Fails if any file of Go, C, shell or Python that git tracks or would track lacks the SPDX license header on its first line, or
# on the second behind the one that names its interpreter, or if a file of the driver pib, which has another license than the
# rest, does not say so in its first lines.
set -euo pipefail
missing=0 seen=0
files() { git ls-files -z --cached --others --exclude-standard -- "$@"; }
while IFS= read -r -d '' f; do
  [[ -f "$f" ]] || continue
  seen=$((seen + 1))
  if [[ "$(head -n1 "$f")" != "// SPDX-License-Identifier: Apache-2.0" ]]; then
    echo "missing SPDX header: $f"; missing=1
  fi
done < <(files '*.go' '*.c' '*.h' ':!third_party/pib')
while IFS= read -r -d '' f; do
  [[ -f "$f" ]] || continue
  seen=$((seen + 1))
  if [[ "$(head -n2 "$f" | grep -v '^#!' | head -n1)" != "# SPDX-License-Identifier: Apache-2.0" ]]; then
    echo "missing SPDX header: $f"; missing=1
  fi
done < <(files '*.sh' '*.py' ':!third_party/pib')
while IFS= read -r -d '' f; do
  [[ -f "$f" ]] || continue
  seen=$((seen + 1))
  if ! head -n15 "$f" | grep -qi 'under the GPL version 2 or BSD license'; then
    echo "missing licence notice: $f"; missing=1
  fi
done < <(files 'third_party/pib/*.c' 'third_party/pib/*.h')
for said in 'GENERAL PUBLIC LICENSE' 'OpenIB.org BSD'; do
  grep -qi "$said" third_party/pib/LICENSE || { echo "third_party/pib/LICENSE has no $said"; missing=1; }
done
# How git ended is lost above, and without a repository it lists nothing.
((seen)) || { echo "check-spdx.sh: git lists no source here" >&2; exit 1; }
exit $missing
