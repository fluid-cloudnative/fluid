#!/bin/bash
set -e

for crdfile in $(find /fluid/crds/*.yaml);
do
  crdshort=${crdfile#*_}
  if [[ $(kubectl get --ignore-not-found -f $crdfile | wc -l) -gt 0 ]]; then
    echo "$crdshort founded, replacing its crd..."
    # Older installations may have a Namespaced CacheRuntimeClass CRD. Its scope
    # is now Cluster, but CRD scope is immutable and requires recreation.
    # WARNING: force replacement deletes existing CacheRuntimeClass resources;
    # back them up and migrate them to cluster scope before upgrading.
    if [[ "$crdshort" == "cacheruntimeclasses.yaml" ]] && \
      [[ $(kubectl get -f "$crdfile" -o jsonpath='{.spec.scope}') == "Namespaced" ]]; then
      echo "Detected incompatible $crdshort, force replacing its crd..."
      kubectl replace --force -f "$crdfile"
    else
      kubectl replace -f "$crdfile"
    fi
  else
    echo "$crdshort not founded, applying its crd..."
    kubectl create -f $crdfile
  fi
done
