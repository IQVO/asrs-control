#!/usr/bin/env python3
"""analytics read side (ADR 0006): off by default, one pod when colocated.

Renders the chart and asserts:
  (a) analytics.enabled=false (the default): the render is BYTE-IDENTICAL to a render that never mentions
      analytics (legacy unchanged), and no object, binary or env of the read side appears;
  (b) enabled, analytics.colocate=false: two Deployments (projector, reports), the reports Service selects exactly
      the reports one, the Secret exists unless existingSecret names one;
  (c) enabled, analytics.colocate=true: ONE Deployment with the two containers, no separate projector/reports
      Deployment, the Service selects exactly it and its named targetPort resolves to exactly one containerPort,
      the same number as the split render; the read side costs one pod, the split layout two;
  (d) env contract: every variable cmd/asrs-projector and cmd/asrs-reports read is rendered by its container, and
      neither container carries the OLTP DATABASE_URL, the api ConfigMap or the MQTT link;
  (e) refusals: no analytical database, no Kafka, a colocated pod with two replicas, a reserved extraEnv name;
  (f) the Kong route: off by default; on, a /reports prefix rewrite with the regex-priority annotation.

Run: python3 charts/asrs-control/tests/test_analytics.py
Needs: helm (HELM overrides the binary), PyYAML. It never skips: a missing tool is a failure.
"""

from __future__ import annotations

import os
import re
import subprocess
from pathlib import Path

import yaml

CHART_DIR = Path(__file__).resolve().parents[1]
REPO = CHART_DIR.parents[1]
HELM = os.environ.get("HELM", "helm")
COMP = "app.kubernetes.io/component"
BASE = ["-f", str(CHART_DIR / "ci" / "default-values.yaml")]
ANALYTICS = ["analytics.enabled=true", "analytics.database.existingSecret=asrs-control-analytics-db"]


def helm(*sets: str, expect_ok: bool = True) -> str:
    cmd = [HELM, "template", "asrs-control", str(CHART_DIR), *BASE]
    for s in sets:
        cmd += ["--set", s]
    r = subprocess.run(cmd, capture_output=True, text=True)
    if expect_ok and r.returncode != 0:
        raise SystemExit(f"FAIL: helm template {' '.join(sets)}:\n{r.stderr}")
    if not expect_ok and r.returncode == 0:
        raise SystemExit(f"FAIL: helm template {' '.join(sets)} rendered, it must be refused")
    return r.stdout


def docs(text: str) -> list[dict]:
    return [d for d in yaml.safe_load_all(text) if d]


def fail(msg: str) -> None:
    raise SystemExit(f"FAIL: {msg}")


def containers(d: dict) -> dict[str, dict]:
    return {c["name"]: c for c in d["spec"]["template"]["spec"]["containers"]}


def env_names(c: dict) -> set[str]:
    return {e["name"] for e in c.get("env", [])}


def go_env_names(*paths: str) -> set[str]:
    names: set[str] = set()
    for p in paths:
        for f in (REPO / p).glob("*.go"):
            if f.name.endswith("_test.go"):
                continue
            names |= set(re.findall(r'(?:Getenv|getenv|env|orDefault)\("([A-Z][A-Z0-9_]*)"', f.read_text()))
    return names


def main() -> None:
    # (a) legacy unchanged
    default = helm()
    if default != helm("analytics.enabled=false"):
        fail("analytics.enabled=false must render byte-identical to the default")
    if re.search(r"asrs-projector|asrs-reports|analytics|/reports", default):
        fail("the default render mentions the analytics read side")

    # (b) split
    split = docs(helm(*ANALYTICS))
    deps = {d["metadata"]["name"]: d for d in split if d["kind"] == "Deployment"}
    proj, reps = deps.get("asrs-control-projector"), deps.get("asrs-control-reports")
    if not proj or not reps or "asrs-control-analytics" in deps:
        fail(f"split layout wants the projector and reports Deployments, got {sorted(deps)}")
    if set(containers(proj)) != {"projector"} or set(containers(reps)) != {"reports"}:
        fail("each split Deployment holds exactly its own container")
    svc = next(d for d in split if d["kind"] == "Service" and d["metadata"]["name"] == "asrs-control-reports")
    if svc["spec"]["selector"].get(COMP) != "analytics-reports":
        fail("the reports Service must select the reports Deployment")
    if any(d["kind"] == "Secret" and "analytics" in d["metadata"]["name"] for d in split):
        fail("an existingSecret must suppress the rendered Secret")
    secret = [d for d in docs(helm("analytics.enabled=true", "analytics.database.projectorUrl=postgres://p@h/a"))
              if d["kind"] == "Secret" and d["metadata"]["name"] == "asrs-control-analytics-db"]
    if len(secret) != 1 or secret[0]["stringData"]["ANALYTICS_READER_DATABASE_URL"] != "postgres://p@h/a":
        fail("projectorUrl alone must render the Secret, the reader DSN falling back to it")

    # (c) colocated: one pod
    colo = docs(helm(*ANALYTICS, "analytics.colocate=true"))
    cdeps = {d["metadata"]["name"]: d for d in colo if d["kind"] == "Deployment"}
    one = cdeps.get("asrs-control-analytics")
    if not one or "asrs-control-projector" in cdeps or "asrs-control-reports" in cdeps:
        fail(f"colocated layout wants ONE analytics Deployment, got {sorted(cdeps)}")
    if set(containers(one)) != {"projector", "reports"} or one["spec"]["replicas"] != 1:
        fail("the colocated pod holds the projector and reports containers, one replica")
    for name, standalone in (("projector", proj), ("reports", reps)):
        if containers(one)[name] != containers(standalone)[name]:
            fail(f"the {name} container differs between the colocated and the split layout")
    svc = next(d for d in colo if d["kind"] == "Service" and d["metadata"]["name"] == "asrs-control-reports")
    if svc["spec"]["selector"].get(COMP) != "analytics":
        fail("the reports Service must select the colocated Deployment")
    labels = one["spec"]["template"]["metadata"]["labels"]
    if not all(labels.get(k) == v for k, v in svc["spec"]["selector"].items()):
        fail("the reports Service selector does not match the colocated pod")
    ports = [p for c in containers(one).values() for p in c["ports"] if p["name"] == svc["spec"]["ports"][0]["targetPort"]]
    split_http = [p for p in containers(reps)["reports"]["ports"] if p["name"] == "http"]
    if len(ports) != 1 or ports[0]["containerPort"] != split_http[0]["containerPort"]:
        fail("the named targetPort must resolve to exactly one containerPort, the same as the split layout")
    pods = lambda ds: sum(d["spec"]["replicas"] for d in ds if d["kind"] == "Deployment" and "analytics" in d["spec"]["template"]["metadata"]["labels"].get(COMP, ""))
    if pods(colo) != 1 or pods(split) != 2:
        fail(f"pods: colocated {pods(colo)} (want 1), split {pods(split)} (want 2)")
    # nothing outside the analytics objects changes with the flag
    own = ("asrs-control-projector", "asrs-control-reports", "asrs-control-analytics")
    strip = lambda ds: [d for d in ds if d["metadata"]["name"] not in own]
    if strip(colo) != strip(split):
        fail("analytics.colocate must change only the analytics Deployments and the reports Service selector")

    # (d) env contract
    for comp, path, c in (("projector", "cmd/asrs-projector", containers(one)["projector"]), ("reports", "cmd/asrs-reports", containers(one)["reports"])):
        want = go_env_names(path, "internal/adapters/outbound/telemetry") - {"ANALYTICS_DATABASE_URL" if comp == "reports" else "ANALYTICS_READER_DATABASE_URL"}
        want |= {"SERVICE_VERSION", "ENVIRONMENT"}
        missing = {n for n in want if n not in env_names(c)} - {"OTEL_EXPORTER_OTLP_ENDPOINT"}
        if len(want) < 6 or missing:
            fail(f"the {comp} container does not render {sorted(missing)} that its binary reads (scan found {sorted(want)})")
        if "DATABASE_URL" in env_names(c) or "envFrom" in c or any(n.startswith("MQTT") for n in env_names(c)):
            fail(f"the {comp} container must not carry the OLTP DATABASE_URL, the api ConfigMap or the MQTT link")
    if "ANALYTICS_READER_DATABASE_URL" in env_names(containers(one)["projector"]) or "ANALYTICS_DATABASE_URL" in env_names(containers(one)["reports"]):
        fail("each container gets only its own DSN: the projector the writer, the reports the reader")
    if "KAFKA_BROKERS" in env_names(containers(one)["reports"]):
        fail("the reports container needs no Kafka")
    if next(e for e in containers(one)["projector"]["env"] if e["name"] == "ANALYTICS_CONSUMER_GROUP")["value"] != "asrs-control-analytics":
        fail("the consumer group must be asrs-control-analytics")

    # (e) refusals
    helm("analytics.enabled=true", expect_ok=False)  # no analytical database
    helm(*ANALYTICS, "kafka.brokers=", expect_ok=False)
    helm(*ANALYTICS, "analytics.colocate=true", "analytics.reports.replicaCount=2", expect_ok=False)
    helm(*ANALYTICS, "extraEnv[0].name=OTEL_SERVICE_NAME", "extraEnv[0].value=x", expect_ok=False)
    helm(*ANALYTICS, "analytics.reports.replicaCount=2")  # split layout may scale the readers

    # (f) route
    if "HTTPRoute" in helm(*ANALYTICS) and "asrs-control-reports" in [d["metadata"]["name"] for d in docs(helm(*ANALYTICS)) if d["kind"] == "HTTPRoute"]:
        fail("the reports route must be off by default")
    route = next(d for d in docs(helm(*ANALYTICS, "analytics.reports.route.enabled=true", "analytics.reports.route.parentRefs[0].name=gw",
                                      "kongPlugins.cors.enabled=true"))
                 if d["kind"] == "HTTPRoute" and d["metadata"]["name"] == "asrs-control-reports")
    rule = route["spec"]["rules"][0]
    if rule["matches"][0]["path"]["value"] != "/api/asrs-control/reports" or rule["filters"][0]["urlRewrite"]["path"]["replacePrefixMatch"] != "/reports":
        fail("the route must map /api/asrs-control/reports to /reports")
    if route["metadata"]["annotations"].get("konghq.com/regex-priority") != "10" or "cors" not in route["metadata"]["annotations"].get("konghq.com/plugins", ""):
        fail("the route needs the regex-priority annotation and the chart's Kong plugins")
    if rule["backendRefs"][0]["name"] != "asrs-control-reports":
        fail("the route must target the reports Service")
    print("ok: analytics off by default (byte-identical); split = 2 pods, colocated = 1 pod; env contract, refusals and route hold")


if __name__ == "__main__":
    main()
