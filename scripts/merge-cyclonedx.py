"""Merge CycloneDX component lists into one bill of materials."""

import json
import sys


def main() -> None:
    components = []
    seen = set()
    for path in sys.argv[1:]:
        with open(path, encoding="utf-8") as handle:
            document = json.load(handle)
        for component in document.get("components") or []:
            key = (component.get("type"), component.get("name"), component.get("version"))
            if key in seen:
                continue
            seen.add(key)
            components.append(component)
    bom = {
        "bomFormat": "CycloneDX",
        "specVersion": "1.5",
        "version": 1,
        "metadata": {"component": {"type": "application", "name": "nexus402", "version": "1.0.0"}},
        "components": components,
    }
    json.dump(bom, sys.stdout, indent=2)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
