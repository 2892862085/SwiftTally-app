"""解析 contracts/openapi.yaml，输出操作清单与 Schema 索引，供 Go 后端开发对照。

用法: python tools/parse_openapi.py
产出:
  backend/.cache/operations.md   全部操作的 method/path/权限/里程碑/请求体/响应/错误码
  backend/.cache/schemas.md      全部 Schema 的字段与约束
"""
import os
import sys

import yaml

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SRC = os.path.join(ROOT, "contracts", "openapi.yaml")
OUT_DIR = os.path.join(ROOT, "backend", ".cache")


def ref_name(node):
    if isinstance(node, dict) and "$ref" in node:
        return node["$ref"].rsplit("/", 1)[-1]
    return None


def type_of(node):
    if not isinstance(node, dict):
        return ""
    r = ref_name(node)
    if r:
        return r
    if "anyOf" in node or "oneOf" in node:
        key = "anyOf" if "anyOf" in node else "oneOf"
        parts = [type_of(x) for x in node[key]]
        return " | ".join(p for p in parts if p)
    if "allOf" in node:
        parts = [type_of(x) for x in node["allOf"]]
        return " & ".join(p for p in parts if p)
    t = node.get("type")
    if t == "array":
        return "array<%s>" % type_of(node.get("items", {}))
    if t == "object":
        return "object"
    if "enum" in node:
        return "%s(%s)" % (t or "", "|".join(str(e) for e in node["enum"]))
    return t or ""


def main():
    with open(SRC, encoding="utf-8") as f:
        spec = yaml.safe_load(f)

    os.makedirs(OUT_DIR, exist_ok=True)

    # ---- operations ----
    ops = []
    for path, item in spec.get("paths", {}).items():
        for method in ("get", "post", "put", "patch", "delete"):
            op = item.get(method)
            if not op:
                continue
            body = op.get("requestBody") or {}
            body_schema = ""
            content = body.get("content") or {}
            for _ct, cv in content.items():
                body_schema = type_of(cv.get("schema", {}))
            resp = {}
            for code, rv in (op.get("responses") or {}).items():
                rc = rv.get("content") or {}
                rs = ""
                for _ct, cv in rc.items():
                    rs = type_of(cv.get("schema", {}))
                resp[code] = rs or rv.get("description", "")
            params = []
            for p in op.get("parameters") or []:
                if "$ref" in p:
                    params.append("[%s]" % ref_name(p))
                else:
                    params.append(
                        "%s:%s%s" % (
                            p.get("name"),
                            p.get("in"),
                            "?" if not p.get("required") else "",
                        )
                    )
            ops.append(
                {
                    "id": op.get("operationId"),
                    "method": method.upper(),
                    "path": path,
                    "perm": op.get("x-permission", ""),
                    "milestone": op.get("x-milestone", ""),
                    "internal": bool(op.get("x-internal")),
                    "summary": op.get("summary", ""),
                    "desc": op.get("description", ""),
                    "params": params,
                    "body": body_schema,
                    "resp": resp,
                    "errors": op.get("x-error-codes") or {},
                }
            )

    lines = ["# SwiftTally 操作清单（由 openapi.yaml 生成）", "",
             "共 %d 个操作。" % len(ops), ""]
    for o in ops:
        lines.append("## %s" % o["id"])
        lines.append("- %s %s" % (o["method"], o["path"]))
        lines.append("- 权限: %s | 里程碑: %s%s" % (
            o["perm"], o["milestone"], " | 内部" if o["internal"] else ""))
        lines.append("- 说明: %s" % o["desc"])
        if o["params"]:
            lines.append("- 参数: %s" % ", ".join(o["params"]))
        if o["body"]:
            lines.append("- 请求体: %s" % o["body"])
        for code in sorted(o["resp"]):
            lines.append("- 响应 %s: %s" % (code, o["resp"][code]))
        if o["errors"]:
            lines.append("- 特定错误码: %s" % ", ".join(
                "%s=%s" % (k, v) for k, v in o["errors"].items()))
        lines.append("")

    with open(os.path.join(OUT_DIR, "operations.md"), "w", encoding="utf-8") as f:
        f.write("\n".join(lines))

    # ---- schemas ----
    schemas = spec.get("components", {}).get("schemas", {})
    sl = ["# SwiftTally Schema 索引（由 openapi.yaml 生成）", "",
          "共 %d 个 Schema。" % len(schemas), ""]
    for name in sorted(schemas):
        s = schemas[name]
        sl.append("## %s (%s)" % (name, type_of(s)))
        if s.get("description"):
            sl.append("- 说明: %s" % s["description"])
        req = set(s.get("required") or [])
        props = s.get("properties") or {}
        for pn, pv in props.items():
            extra = []
            if pv.get("format"):
                extra.append(pv["format"])
            if "enum" in pv:
                extra.append("enum=" + "|".join(str(e) for e in pv["enum"]))
            if "maxLength" in pv:
                extra.append("maxLen=%s" % pv["maxLength"])
            if "minimum" in pv:
                extra.append("min=%s" % pv["minimum"])
            if "maximum" in pv:
                extra.append("max=%s" % pv["maximum"])
            if pv.get("description"):
                extra.append(pv["description"])
            sl.append("  - %s%s: %s%s" % (
                pn,
                "" if pn in req else "?",
                type_of(pv),
                ("  [" + "; ".join(extra) + "]") if extra else "",
            ))
        sl.append("")

    with open(os.path.join(OUT_DIR, "schemas.md"), "w", encoding="utf-8") as f:
        f.write("\n".join(sl))

    print("operations: %d -> %s" % (len(ops), os.path.join(OUT_DIR, "operations.md")))
    print("schemas: %d -> %s" % (len(schemas), os.path.join(OUT_DIR, "schemas.md")))
    by_m = {}
    for o in ops:
        by_m[o["milestone"]] = by_m.get(o["milestone"], 0) + 1
    print("按里程碑:", by_m)
    print("内部操作:", [o["id"] for o in ops if o["internal"]])


if __name__ == "__main__":
    sys.exit(main())
