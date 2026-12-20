#!/usr/bin/env python3
"""Build the two upgrade ZIP packages used by the VM test (manifest + a k8s Deployment)."""
import json, sys, zipfile

out = sys.argv[1] if len(sys.argv) > 1 else "/tmp"
for name, ver, probe in [("a", "2.6.2", "otci-upgrade-probe-a"), ("b", "2.6.3", "otci-upgrade-probe-b")]:
    dep = """apiVersion: apps/v1
kind: Deployment
metadata:
  name: %s
  namespace: default
spec:
  replicas: 0
  selector:
    matchLabels: {app: %s}
  template:
    metadata:
      labels: {app: %s}
    spec:
      containers:
        - name: probe
          image: otci/selftest:1
""" % (probe, probe, probe)
    with zipfile.ZipFile("%s/upg-%s.zip" % (out, name), "w") as z:
        z.writestr("manifest.json", json.dumps({"version": ver, "image": "opentci/imgservice:" + ver}))
        z.writestr("deployment.yaml", dep)
    print("built %s/upg-%s.zip" % (out, name))
