#!/bin/bash

testname="curvine cache runtime basic e2e"

dataset_name="curvine-demo"
ref_dataset_name="curvine-demo-ref"
write_job_name="write-job"
read_job_name="read-job"
read_ref_job_name="read-ref-job"
bucket_create_job_name="minio-bucket-create"

function syslog() {
    echo ">>> $1"
}

function panic() {
    local err_msg=$1
    syslog "test \"$testname\" failed: $err_msg"
    exit 1
}

function setup() {
    # minio 需要有 bucket 才能被 curvine 挂载
    kubectl create -f test/gha-e2e/curvine/minio.yaml

    kubectl create -f test/gha-e2e/curvine/minio_create_bucket.yaml
    wait_job_completed "$bucket_create_job_name"
}

function create_dataset() {
    kubectl create -f test/gha-e2e/curvine/cacheruntimeclass.yaml || panic "cannot create the CacheRuntimeClass"
    kubectl create -f test/gha-e2e/curvine/dataset.yaml || panic "cannot create the Dataset"
    # The template requests 100m CPU. Only the merge with this override is invalid.
    local runtime
    runtime=$(kubectl patch --local -f test/gha-e2e/curvine/cacheruntime.yaml --type merge \
        -p '{"spec":{"worker":{"resources":{"limits":{"cpu":"50m"}}}}}' -o json) || panic "cannot prepare the conflicting CacheRuntime"
    kubectl create -f - <<< "$runtime" || panic "cannot create the CacheRuntime"

    wait_for_worker_cpu_conflict RuntimeResourceCreationConflict
    kubectl patch cacheruntime "$dataset_name" --type merge -p '{"spec":{"worker":{"resources":{"limits":{"cpu":null}}}}}' || panic "cannot remove the conflicting CPU limit"
}

function wait_for_worker_cpu_conflict() {
    local expected_reason=$1
    local target="cacheruntime/$dataset_name"
    local condition='.status.conditions[?(@.type=="ResourcesSynced")]'
    local reason message uid warnings
    kubectl wait --for=condition=ResourcesSynced=False "$target" --timeout=150s || panic "ResourcesSynced did not report a conflict"
    reason=$(kubectl get "$target" -ojsonpath="{${condition}.reason}") || panic "cannot read condition reason"
    message=$(kubectl get "$target" -ojsonpath="{${condition}.message}") || panic "cannot read condition message"
    if [[ "$reason" != "$expected_reason" || "$message" != *worker* || "$message" != *"cpu request 100m exceeds limit 50m"* ]]; then
        panic "unexpected worker resource conflict: $reason $message"
    fi
    uid=$(kubectl get "$target" -ojsonpath='{.metadata.uid}') || panic "cannot read CacheRuntime UID"
    local deadline=$((SECONDS + 60))
    while true; do
        warnings=$(kubectl get events --field-selector "involvedObject.uid=$uid,type=Warning,reason=RuntimeResourcesConflict" \
            -ojsonpath='{range .items[*]}{.message}{"\n"}{end}') || panic "cannot read resource warnings"
        grep -Fxq -- "$message" <<< "$warnings" && break
        (( SECONDS < deadline )) || panic "no Warning matching the ResourcesSynced condition: $message"
        sleep 2
    done
    syslog "Verified the ResourcesSynced condition and matching Warning: $message"
}

function wait_dataset_bound() {
    local deadline=600 # 10 minutes
    local last_state=""
    local log_interval=0
    local log_times=0
    while true; do
        last_state=$(kubectl get dataset $dataset_name -ojsonpath='{@.status.phase}')
        if [[ $log_interval -eq 3 ]]; then
            log_times=$((log_times + 1))
            syslog "checking dataset.status.phase==Bound (already $((log_times * log_interval * 5))s, last state: $last_state)"
            if [[ $((log_times * log_interval * 5)) -ge $deadline ]]; then
                panic "timeout for ${deadline}s!"
            fi
            log_interval=0
        fi

        if [[ "$last_state" == "Bound" ]]; then
            break
        fi
        log_interval=$((log_interval + 1))
        sleep 5
    done
    syslog "Found dataset $dataset_name status.phase==Bound"
}

function wait_cache_client_ready() {
    local deadline=180 # 3 minutes
    local client_component_name="${dataset_name}-client"
    local client_selector="cacheruntime.fluid.io/component-name=${client_component_name}"
    local last_phase=""
    local runtime_ready_replicas=""
    local runtime_desired_replicas=""
    local ds_ready_replicas=""
    local ds_desired_replicas=""
    local pod_states=""
    local log_interval=0
    local log_times=0

    while true; do
        last_phase=$(kubectl get cacheruntime "$dataset_name" -ojsonpath='{@.status.client.phase}')
        runtime_ready_replicas=$(kubectl get cacheruntime "$dataset_name" -ojsonpath='{@.status.client.readyReplicas}')
        runtime_desired_replicas=$(kubectl get cacheruntime "$dataset_name" -ojsonpath='{@.status.client.desiredReplicas}')
        ds_ready_replicas=$(kubectl get daemonset "$client_component_name" -ojsonpath='{@.status.numberReady}' 2>/dev/null)
        ds_desired_replicas=$(kubectl get daemonset "$client_component_name" -ojsonpath='{@.status.desiredNumberScheduled}' 2>/dev/null)
        pod_states=$(kubectl get pod -l "$client_selector" -ojsonpath='{range .items[*]}{.metadata.name}:{range .status.containerStatuses[*]}{.ready}{end}:{.status.phase}{" "}{end}' 2>/dev/null)

        if [[ $log_interval -eq 3 ]]; then
            log_times=$((log_times + 1))
            syslog "checking cache client readiness (already $((log_times * log_interval * 5))s, runtime phase: ${last_phase:-<empty>}, runtime ready/desired: ${runtime_ready_replicas:-<empty>}/${runtime_desired_replicas:-<empty>}, ds ready/desired: ${ds_ready_replicas:-<empty>}/${ds_desired_replicas:-<empty>}, pods: ${pod_states:-<empty>})"
            if [[ $((log_times * log_interval * 5)) -ge $deadline ]]; then
                panic "timeout waiting for cache client pod ready after ${deadline}s"
            fi
            log_interval=0
        fi

        if kubectl rollout status daemonset/"$client_component_name" --timeout=5s >/dev/null 2>&1 && \
            kubectl wait --for=condition=Ready --timeout=5s pod -l "$client_selector" >/dev/null 2>&1; then
            break
        fi

        log_interval=$((log_interval + 1))
        sleep 5
    done

    syslog "Found ready cache client pod for $dataset_name"
}

function wait_cache_worker_ready() {
    local deadline=180 # 3 minutes
    local worker_component_name="${dataset_name}-worker"
    local worker_selector="cacheruntime.fluid.io/component-name=${worker_component_name}"
    local last_phase=""
    local runtime_ready_replicas=""
    local runtime_desired_replicas=""
    local asts_ready_replicas=""
    local asts_desired_replicas=""
    local pod_states=""
    local log_interval=0
    local log_times=0

    while true; do
        last_phase=$(kubectl get cacheruntime "$dataset_name" -ojsonpath='{@.status.worker.phase}')
        runtime_ready_replicas=$(kubectl get cacheruntime "$dataset_name" -ojsonpath='{@.status.worker.readyReplicas}')
        runtime_desired_replicas=$(kubectl get cacheruntime "$dataset_name" -ojsonpath='{@.status.worker.desiredReplicas}')
        asts_ready_replicas=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{@.status.readyReplicas}' 2>/dev/null)
        asts_desired_replicas=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{@.spec.replicas}' 2>/dev/null)

        pod_states=$(kubectl get pod -l "$worker_selector" -ojsonpath='{range .items[*]}{.metadata.name}:{range .status.containerStatuses[*]}{.ready}{end}:{.status.phase}{" "}{end}' 2>/dev/null)

        if [[ $log_interval -eq 3 ]]; then
            log_times=$((log_times + 1))
            syslog "checking cache worker readiness (already $((log_times * log_interval * 5))s, runtime phase: ${last_phase:-<empty>}, runtime ready/desired: ${runtime_ready_replicas:-<empty>}/${runtime_desired_replicas:-<empty>}, advanced sts ready/desired: ${asts_ready_replicas:-<empty>}/${asts_desired_replicas:-<empty>}, pods: ${pod_states:-<empty>})"
            if [[ $((log_times * log_interval * 5)) -ge $deadline ]]; then
                panic "timeout waiting for cache worker pod ready after ${deadline}s"
            fi
            log_interval=0
        fi

        if [[ "$last_phase" == "Ready" ]] && \
            [[ -n "$runtime_desired_replicas" ]] && \
            [[ "$runtime_desired_replicas" != "0" ]] && \
            [[ "$runtime_ready_replicas" == "$runtime_desired_replicas" ]] && \
            kubectl wait --for=condition=Ready --timeout=5s pod -l "$worker_selector" >/dev/null 2>&1 ; then
            break
        fi

        log_interval=$((log_interval + 1))
        sleep 5
    done

    syslog "Found ready cache worker pod for $dataset_name"
}

function create_reference_dataset() {
    # Note: ThinRuntime will be automatically created by Dataset Controller
    # when a reference dataset (mountPoint: dataset://...) is created
    kubectl create -f test/gha-e2e/curvine/ref-dataset.yaml

    if [[ -z "$(kubectl get dataset $ref_dataset_name -oname)" ]]; then
        panic "failed to create reference dataset $ref_dataset_name"
    fi
}

function wait_reference_dataset_bound() {
    local deadline=600 # 10 minutes
    local last_state=""
    local log_interval=0
    local log_times=0
    while true; do
        last_state=$(kubectl get dataset $ref_dataset_name -ojsonpath='{@.status.phase}')
        if [[ $log_interval -eq 3 ]]; then
            log_times=$((log_times + 1))
            syslog "checking reference dataset.status.phase==Bound (already $((log_times * log_interval * 5))s, last state: $last_state)"
            if [[ $((log_times * log_interval * 5)) -ge $deadline ]]; then
                panic "timeout for ${deadline}s!"
            fi
            log_interval=0
        fi

        if [[ "$last_state" == "Bound" ]]; then
            break
        fi
        log_interval=$((log_interval + 1))
        sleep 5
    done
    syslog "Found reference dataset $ref_dataset_name status.phase==Bound"
}

function create_job() {
    local job_file=$1
    local job_name=$2
    kubectl create -f "$job_file"

    if [[ -z "$(kubectl get job "$job_name" -oname)" ]]; then
        panic "failed to create job $job_name"
    fi
}

function wait_job_completed() {
    local job_name=$1
    local succeed=""
    local deadline=600
    local counter=0
    local job_failed=""
    while true; do
        succeed=$(kubectl get job "$job_name" -ojsonpath='{@.status.succeeded}')
        [[ -z "$succeed" ]] && succeed=0

        if [[ "$succeed" -ge "1" ]]; then
            break
        fi

        # Only fail when the job controller itself marks the job as Failed
        # (i.e. all backoffLimit retries are exhausted), not on first pod failure.
        job_failed=$(kubectl get job "$job_name" \
            -ojsonpath='{.status.conditions[?(@.type=="Failed")].status}' 2>/dev/null || true)
        if [[ "$job_failed" == "True" ]]; then
            panic "job $job_name failed when accessing data (all retries exhausted)"
        fi

        counter=$((counter + 1))
        if [[ $((counter * 5)) -ge $deadline ]]; then
            panic "timeout ${deadline}s waiting for job $job_name to complete"
        fi
        sleep 5
    done
    syslog "Found succeeded job $job_name"
}

function dump_env_and_clean_up() {
    local exit_code=$?
    if [[ $exit_code -ne 0 ]]; then
        bash tools/diagnose-fluid-curvine.sh collect --name $dataset_name --namespace default --collect-path ./e2e-tmp/testcase-curvine.tgz
        syslog "=== Diagnostic logs for failed test ==="
        syslog "--- cacheruntime-controller logs (last 100 lines) ---"
        kubectl logs -n fluid-system -l control-plane=cacheruntime-controller -c manager --tail=100 2>&1 || true
        syslog "--- CacheRuntime describe ---"
        kubectl describe cacheruntime $dataset_name 2>&1 || true
        syslog "--- Dataset describe ---"
        kubectl describe dataset $dataset_name 2>&1 || true
        syslog "--- Pods in default namespace ---"
        kubectl get pods -n default -owide 2>&1 || true
        syslog "--- Events in default namespace ---"
        kubectl get events -n default --sort-by='.lastTimestamp' 2>&1 || true
        syslog "=== End of diagnostic logs ==="
    fi
    syslog "Cleaning up resources for testcase $testname"
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/read_ref_job.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/read_job.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/write_job.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/dataload.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/dataload_runafter_removed.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/ref-dataset.yaml
    # ThinRuntime will be automatically deleted when reference dataset is deleted
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/dataset.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/cacheruntime.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/cacheruntimeclass.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/minio.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/minio_create_bucket.yaml
}

function create_dataload() {
    kubectl create -f test/gha-e2e/curvine/dataload.yaml
}

function wait_dataload_completed() {
    local dataload_name=$1
    local log_interval=0
    local status
    while true; do
        status=$(kubectl get dataload "$dataload_name" -ojsonpath='{@.status.phase}')
        if [[ "$status" == "Complete" ]]; then
            syslog "dataload $dataload_name status.phase==Complete"
            break
        fi
        # wait at most 60 seconds
        if [[ $log_interval -ge 12 ]]; then
            panic "dataload $dataload_name status is $status, not complete for 60s!"
        fi
        sleep 5
        log_interval=$((log_interval + 1))
    done
    syslog "Found succeeded dataload_name $dataload_name"
}

# dataset_controller_restarts prints "<pod>=<restartCount>" for every dataset-controller pod, so a
# crash shows up either as a higher restart count or as a replaced pod.
function dataset_controller_restarts() {
    kubectl get pods -n fluid-system -l control-plane=dataset-controller \
        -ojsonpath='{range .items[*]}{.metadata.name}={.status.containerStatuses[?(@.name=="manager")].restartCount}{" "}{end}'
}

function fail_dataload_runafter_removed() {
    local dataload_name=$1
    local manifest=$2
    local err_msg=$3
    local pod

    syslog "--- DataLoad $dataload_name ---"
    kubectl get dataload "$dataload_name" -oyaml 2>&1 || true
    syslog "--- Events of DataLoad $dataload_name ---"
    kubectl get events --field-selector "involvedObject.kind=DataLoad,involvedObject.name=$dataload_name" 2>&1 || true
    syslog "--- dataset-controller pods ---"
    kubectl get pods -n fluid-system -l control-plane=dataset-controller -owide 2>&1 || true
    for pod in $(kubectl get pods -n fluid-system -l control-plane=dataset-controller -oname); do
        syslog "--- previous dataset-controller container logs of $pod (if it restarted) ---"
        kubectl logs -n fluid-system "$pod" -c manager --previous --tail=60 2>&1 || true
    done
    # Marking the DataLoad for deletion stops a crash-looping dataset-controller from picking it up
    # again, since the DataFlow reconciler skips objects that are being deleted.
    kubectl delete --ignore-not-found --wait=false -f "$manifest" || true
    panic "$err_msg"
}

# A data operation keeps status.waitingFor.operationComplete=true while it waits for the operation
# in spec.runAfter. Removing spec.runAfter at that point must release it like a normal DataLoad;
# the DataFlow reconciler used to dereference the missing runAfter and crash-loop dataset-controller.
function verify_dataload_runafter_removed() {
    local dataload_name="curvine-dataload-runafter-removed"
    local manifest="test/gha-e2e/curvine/dataload_runafter_removed.yaml"
    local phase=""
    local waiting=""
    local not_found_event=""
    local restarts_before=""
    local restarts_now=""
    local i

    kubectl create -f "$manifest"

    # Precondition: the DataLoad waits for its preceding operation and the DataFlow reconciler has
    # handled it (it reports the preceding DataLoad as not found), so the check below cannot pass
    # without exercising the DataFlow reconciler.
    for ((i = 0; i < 24; i++)); do
        phase=$(kubectl get dataload "$dataload_name" -ojsonpath='{.status.phase}')
        waiting=$(kubectl get dataload "$dataload_name" -ojsonpath='{.status.waitingFor.operationComplete}')
        not_found_event=$(kubectl get events -oname \
            --field-selector "involvedObject.kind=DataLoad,involvedObject.name=$dataload_name,reason=DataOperationNotFound")
        if [[ "$phase" == "Pending" && "$waiting" == "true" && -n "$not_found_event" ]]; then
            break
        fi
        sleep 5
    done
    if [[ "$phase" != "Pending" || "$waiting" != "true" || -z "$not_found_event" ]]; then
        fail_dataload_runafter_removed "$dataload_name" "$manifest" \
            "DataLoad $dataload_name never waited for its preceding operation (phase: ${phase:-<empty>}, waitingFor.operationComplete: ${waiting:-<empty>}, DataOperationNotFound event: ${not_found_event:-<none>})"
    fi
    syslog "DataLoad $dataload_name is Pending and waiting for its preceding operation"

    restarts_before=$(dataset_controller_restarts)
    # With no dataset-controller pod to compare against, the restart checks below would pass vacuously.
    if [[ ! "$restarts_before" =~ =[0-9]+ ]]; then
        fail_dataload_runafter_removed "$dataload_name" "$manifest" \
            "found no dataset-controller pod restart count to compare against (got: ${restarts_before:-<empty>})"
    fi
    kubectl patch dataload "$dataload_name" --type=json -p '[{"op":"remove","path":"/spec/runAfter"}]'
    syslog "removed spec.runAfter from DataLoad $dataload_name, dataset-controller restarts: $restarts_before"

    # wait at most 180 seconds for the DataLoad to complete
    for ((i = 0; i < 36; i++)); do
        restarts_now=$(dataset_controller_restarts)
        if [[ "$restarts_now" != "$restarts_before" ]]; then
            fail_dataload_runafter_removed "$dataload_name" "$manifest" \
                "dataset-controller restarted after spec.runAfter was removed from DataLoad $dataload_name (before: $restarts_before, now: $restarts_now)"
        fi
        phase=$(kubectl get dataload "$dataload_name" -ojsonpath='{.status.phase}')
        if [[ "$phase" == "Complete" ]]; then
            break
        fi
        sleep 5
    done
    if [[ "$phase" != "Complete" ]]; then
        waiting=$(kubectl get dataload "$dataload_name" -ojsonpath='{.status.waitingFor.operationComplete}')
        fail_dataload_runafter_removed "$dataload_name" "$manifest" \
            "DataLoad $dataload_name did not complete within 180s after spec.runAfter was removed (phase: ${phase:-<empty>}, waitingFor.operationComplete: ${waiting:-<empty>})"
    fi

    restarts_now=$(dataset_controller_restarts)
    if [[ "$restarts_now" != "$restarts_before" ]]; then
        fail_dataload_runafter_removed "$dataload_name" "$manifest" \
            "dataset-controller restarted after spec.runAfter was removed from DataLoad $dataload_name (before: $restarts_before, now: $restarts_now)"
    fi
    syslog "DataLoad $dataload_name completed after spec.runAfter was removed, dataset-controller did not restart"
    kubectl delete -f "$manifest"
}

function scale_worker_and_verify() {
    local target_replicas=$1
    local method=${2:-patch}
    local verify_pods=${3:-true}
    local worker_component_name="${dataset_name}-worker"
    local deadline=180
    local counter=0

    syslog "Scaling worker to $target_replicas replicas (method=$method, verify_pods=$verify_pods)"
    if [[ "$method" == "scale" ]]; then
        # write through the scale subresource, the same path an HPA takes
        kubectl scale cacheruntime/${dataset_name} --replicas=$target_replicas
    else
        kubectl patch cacheruntime $dataset_name --type merge -p "{\"spec\":{\"worker\":{\"replicas\":$target_replicas}}}"
    fi

    # the write lands on the CR synchronously and needs no schedulable node, so the
    # write-path assertions run even on single-node clusters
    local spec_replicas=""
    spec_replicas=$(kubectl get cacheruntime $dataset_name -ojsonpath='{@.spec.worker.replicas}' 2>/dev/null)
    if [[ "$spec_replicas" != "$target_replicas" ]]; then
        panic "cacheruntime spec.worker.replicas mismatch: expected $target_replicas, got ${spec_replicas:-<empty>}"
    fi

    local scale_spec_replicas=""
    scale_spec_replicas=$(kubectl get --raw "/apis/data.fluid.io/v1alpha1/namespaces/default/cacheruntimes/${dataset_name}/scale" 2>/dev/null | grep -o '"spec":{"replicas":[0-9]*' | grep -o '[0-9]*$')
    if [[ "$scale_spec_replicas" != "$target_replicas" ]]; then
        panic "scale subresource spec.replicas mismatch: expected $target_replicas, got ${scale_spec_replicas:-<empty>}"
    fi

    if [[ "$verify_pods" != "true" ]]; then
        syslog "Worker scale write to $target_replicas verified on the CR (pod-count checks skipped: no spare node to schedule extra workers)"
        return 0
    fi

    while true; do
        local ready_replicas=""
        local desired_replicas=""
        ready_replicas=$(kubectl get cacheruntime $dataset_name -ojsonpath='{@.status.worker.readyReplicas}' 2>/dev/null)
        desired_replicas=$(kubectl get cacheruntime $dataset_name -ojsonpath='{@.status.worker.desiredReplicas}' 2>/dev/null)

        if [[ "$ready_replicas" == "$target_replicas" ]] && [[ "$desired_replicas" == "$target_replicas" ]]; then
            break
        fi

        counter=$((counter + 1))
        if [[ $((counter * 5)) -ge $deadline ]]; then
            panic "timeout ${deadline}s waiting for worker scale to $target_replicas (ready: ${ready_replicas:-<empty>}, desired: ${desired_replicas:-<empty>})"
        fi
        sleep 5
    done

    # verify AdvancedStatefulSet replicas match
    local asts_replicas=""
    asts_replicas=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{@.spec.replicas}' 2>/dev/null)
    if [[ "$asts_replicas" != "$target_replicas" ]]; then
        panic "AdvancedStatefulSet replicas mismatch: expected $target_replicas, got $asts_replicas"
    fi

    local asts_ready=""
    asts_ready=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{@.status.readyReplicas}' 2>/dev/null)
    if [[ "$asts_ready" != "$target_replicas" ]]; then
        panic "AdvancedStatefulSet readyReplicas mismatch: expected $target_replicas, got $asts_ready"
    fi

    syslog "Worker scaled to $target_replicas replicas successfully (asts replicas=$asts_replicas, ready=$asts_ready)"
}

function update_worker_resources_and_verify() {
    local worker_component_name="${dataset_name}-worker"
    local worker_selector="cacheruntime.fluid.io/component-name=${worker_component_name}"
    local resources_path="{.spec.template.spec.containers[0].resources}"
    local deadline=300
    local counter=0

    local cpu
    kubectl patch cacheruntime "$dataset_name" --type merge -p '{"spec":{"worker":{"resources":{"limits":{"cpu":"50m"}}}}}' || panic "cannot set the conflicting CPU override"
    wait_for_worker_cpu_conflict RuntimeResourcesConflict
    cpu=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{.spec.template.spec.containers[0].resources.limits.cpu}')
    [[ "$cpu" == "1" ]] || panic "expected worker CPU limit to stay at 1 during the conflict, got '$cpu'"

    # The CacheRuntimeClass template declares requests {cpu 100m, memory 256Mi} and
    # limits {cpu 1, memory 2Gi}. Name only limits.memory on the CacheRuntime: the other
    # three keys must keep their template values (#6173).
    syslog "Raising worker limits.memory to 3Gi on the CacheRuntime"
    kubectl patch cacheruntime "$dataset_name" --type merge -p '{"spec":{"worker":{"resources":{"limits":{"cpu":null,"memory":"3Gi"}}}}}' || panic "cannot correct the worker resources"
    kubectl wait --for=condition=ResourcesSynced=True "cacheruntime/$dataset_name" --timeout=180s || panic "ResourcesSynced did not recover after the spec update"

    while true; do
        local limits_memory=""
        limits_memory=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{.spec.template.spec.containers[0].resources.limits.memory}' 2>/dev/null)
        if [[ "$limits_memory" == "3Gi" ]]; then
            break
        fi

        counter=$((counter + 1))
        if [[ $((counter * 5)) -ge $deadline ]]; then
            panic "timeout ${deadline}s waiting for worker limits.memory to sync to 3Gi (got: ${limits_memory:-<empty>}, resources: $(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath="$resources_path" 2>/dev/null))"
        fi
        sleep 5
    done

    local key want got
    for key in "limits.cpu=1" "requests.cpu=100m" "requests.memory=256Mi"; do
        want=${key#*=}
        got=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath="{.spec.template.spec.containers[0].resources.${key%%=*}}" 2>/dev/null)
        if [[ "$got" != "$want" ]]; then
            panic "worker ${key%%=*} lost the template value: expected $want, got ${got:-<empty>} (resources: $(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath="$resources_path" 2>/dev/null))"
        fi
    done
    syslog "AdvancedStatefulSet resources merged: $(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath="$resources_path")"

    # Wait for the update to reach the pods. The bundled AdvancedStatefulSet controller only
    # updates images in place, so a resources change recreates the pods.
    counter=0
    while true; do
        local generation="" observed="" replicas="" updated="" ready=""
        generation=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{.metadata.generation}' 2>/dev/null)
        observed=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{.status.observedGeneration}' 2>/dev/null)
        replicas=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{.spec.replicas}' 2>/dev/null)
        updated=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{.status.updatedReplicas}' 2>/dev/null)
        ready=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{.status.readyReplicas}' 2>/dev/null)
        if [[ -n "$generation" ]] && [[ "$observed" == "$generation" ]] && \
            [[ "$updated" == "$replicas" ]] && [[ "$ready" == "$replicas" ]]; then
            break
        fi

        counter=$((counter + 1))
        if [[ $((counter * 5)) -ge $deadline ]]; then
            panic "timeout ${deadline}s waiting for worker resources update to roll out (generation: $generation, observed: ${observed:-<empty>}, replicas: $replicas, updated: ${updated:-<empty>}, ready: ${ready:-<empty>})"
        fi
        sleep 5
    done

    local pod_limits_memory="" pod_requests_cpu=""
    pod_limits_memory=$(kubectl get pod -l "$worker_selector" -ojsonpath='{.items[0].spec.containers[0].resources.limits.memory}')
    pod_requests_cpu=$(kubectl get pod -l "$worker_selector" -ojsonpath='{.items[0].spec.containers[0].resources.requests.cpu}')
    if [[ "$pod_limits_memory" != "3Gi" ]] || [[ "$pod_requests_cpu" != "100m" ]]; then
        panic "worker pod resources not updated: limits.memory=${pod_limits_memory:-<empty>}, requests.cpu=${pod_requests_cpu:-<empty>}"
    fi

    wait_cache_worker_ready
    syslog "Worker resources merged onto the template baseline and rolled out"
}

function verify_runtime_class_edit_not_propagated() {
    local worker_component_name="${dataset_name}-worker"
    local class_name="curvine-demo"
    local snapshot_name="fluid-runtime-class-snapshot-${dataset_name}"
    local resources_path='{.spec.template.spec.containers[0].resources}'
    # limits.cpu is not overridden by the CacheRuntime, so with a live class it would follow the edit.
    local class_cpu_path='/topology/worker/template/spec/containers/0/resources/limits/cpu'
    local cpu_jsonpath='{.topology.worker.template.spec.containers[0].resources.limits.cpu}'

    if ! kubectl get configmap "$snapshot_name" >/dev/null 2>&1; then
        panic "CacheRuntimeClass snapshot configmap $snapshot_name not found"
    fi

    local resources_before replicas_before
    resources_before=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath="$resources_path") || panic "cannot read initial worker resources"
    replicas_before=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{.spec.replicas}') || panic "cannot read initial worker replicas"

    local patched_cpu
    syslog "Editing CacheRuntimeClass $class_name worker limits.cpu from 1 to 4"
    patched_cpu=$(kubectl patch cacheruntimeclass "$class_name" --type json \
        -p "[{\"op\":\"test\",\"path\":\"$class_cpu_path\",\"value\":\"1\"},
             {\"op\":\"replace\",\"path\":\"$class_cpu_path\",\"value\":\"4\"}]" -ojsonpath="$cpu_jsonpath") || panic "failed to patch class CPU limit"
    [[ "$patched_cpu" == "4" ]] || panic "patched class has CPU limit '$patched_cpu', expected 4"

    # Edit the CacheRuntime too. Seeing the new replicas on the AdvancedStatefulSet proves a
    # sync ran after the class edit; the class edit itself must not reach the workload.
    local target_replicas=$((replicas_before + 1)) deadline=$((SECONDS + 120))
    kubectl patch cacheruntime "$dataset_name" --type merge -p "{\"spec\":{\"worker\":{\"replicas\":${target_replicas}}}}" || panic "failed to trigger runtime reconciliation"
    until [[ "$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath='{.spec.replicas}')" == "$target_replicas" ]]; do
        (( SECONDS < deadline )) || panic "worker replicas did not reach $target_replicas after the class edit"
        sleep 5
    done

    # The runtime config configmap is not checked: it legitimately changes with the replicas.
    local resources_after=""
    resources_after=$(kubectl get advancedstatefulset "$worker_component_name" -ojsonpath="$resources_path") || panic "cannot read worker resources after the sync"

    kubectl patch cacheruntimeclass "$class_name" --type json \
        -p "[{\"op\":\"replace\",\"path\":\"$class_cpu_path\",\"value\":\"1\"}]" || panic "failed to restore class CPU limit"
    kubectl patch cacheruntime "$dataset_name" --type merge -p "{\"spec\":{\"worker\":{\"replicas\":${replicas_before}}}}" || panic "failed to restore runtime replicas"

    if [[ -z "$resources_before" || "$resources_after" != "$resources_before" ]]; then
        panic "CacheRuntimeClass edit reached worker $worker_component_name: resources $resources_before -> $resources_after"
    fi
    syslog "CacheRuntimeClass edit did not reach the existing CacheRuntime (worker resources: $resources_after)"
}

function delete_dataset_and_runtime() {
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/dataload.yaml
    kubectl delete --ignore-not-found -f test/gha-e2e/curvine/ref-dataset.yaml
    kubectl delete -f test/gha-e2e/curvine/dataset.yaml
    kubectl delete -f test/gha-e2e/curvine/cacheruntime.yaml
}

function wait_runtime_deleted() {
    local deadline=120
    local counter=0
    while true; do
        local remaining=""
        remaining=$(kubectl get advancedstatefulset,daemonset,svc -l "cacheruntime.fluid.io/name=${dataset_name}" -n default -oname 2>/dev/null)
        if [[ -z "$remaining" ]]; then
            break
        fi
        counter=$((counter + 1))
        if [[ $((counter * 5)) -ge $deadline ]]; then
            syslog "remaining resources after deletion: $remaining"
            panic "timeout ${deadline}s waiting for runtime resources to be garbage collected"
        fi
        sleep 5
    done
    syslog "All runtime resources (AdvancedStatefulSet, DaemonSet, Service) garbage collected"

    # verify node labels are cleaned up
    local cache_labels=""
    cache_labels=$(kubectl get nodes -ojsonpath='{range .items[*]}{.metadata.labels}' 2>/dev/null | grep -o "fluid.io/s-default-${dataset_name}[^ ]*" || true)
    if [[ -n "$cache_labels" ]]; then
        panic "node labels not cleaned up: $cache_labels"
    fi
    syslog "Node labels cleaned up successfully"

    # verify PV/PVC are cleaned up
    if kubectl get pvc $dataset_name -n default >/dev/null 2>&1; then
        panic "PVC $dataset_name still exists after deletion"
    fi
    if kubectl get pv default-$dataset_name >/dev/null 2>&1; then
        panic "PV default-$dataset_name still exists after deletion"
    fi
    syslog "PV/PVC cleaned up successfully"
}

function check_dataset_cache_state() {
    local cache_capacity
    cache_capacity=$(kubectl get dataset ${dataset_name} -o jsonpath='{.status.cacheStates.cacheCapacity}' 2>/dev/null)
    if [[ -z "$cache_capacity" ]]; then
        panic "cache_capacity is empty, report summary failed."
    fi
}

function verify_status_selector() {
    local expected_selector="cacheruntime.fluid.io/component-name=${dataset_name}-worker,cacheruntime.fluid.io/name=${dataset_name}"
    local selector=""
    selector=$(kubectl get cacheruntime $dataset_name -ojsonpath='{@.status.selector}' 2>/dev/null)
    if [[ -z "$selector" ]]; then
        panic "cacheruntime $dataset_name status.selector is empty, expected \"$expected_selector\""
    fi
    if [[ "$selector" != "$expected_selector" ]]; then
        panic "cacheruntime $dataset_name status.selector mismatch: expected \"$expected_selector\", got \"$selector\""
    fi

    # the selector must actually discover the worker pods, which is what HPA relies on
    local matched_pods=""
    matched_pods=$(kubectl get pod -l "$selector" -oname 2>/dev/null)
    if [[ -z "$matched_pods" ]]; then
        panic "no pod matched cacheruntime $dataset_name status.selector \"$selector\""
    fi
    syslog "Verified cacheruntime $dataset_name status.selector=\"$selector\" (matches worker pods: $(echo $matched_pods | tr '\n' ' '))"
}

function verify_scale_subresource() {
    # Verify the scale subresource contract an HPA relies on, without running a real HPA:
    # a GET on .../scale must report the worker selector and replicas derived from the CR.
    local scale_path="/apis/data.fluid.io/v1alpha1/namespaces/default/cacheruntimes/${dataset_name}/scale"
    local scale_json=""
    scale_json=$(kubectl get --raw "$scale_path" 2>/dev/null)
    if [[ -z "$scale_json" ]]; then
        panic "failed to read scale subresource of cacheruntime $dataset_name"
    fi

    local expected_selector=""
    expected_selector=$(kubectl get cacheruntime $dataset_name -ojsonpath='{@.status.selector}')
    # autoscaling/v1 ScaleStatus has a single string field "selector": the API server
    # fills it verbatim from the CRD's labelSelectorPath (here .status.selector) and
    # the HPA reads that string to discover the target pods
    if ! grep -Fq "\"selector\":\"${expected_selector}\"" <<< "$scale_json"; then
        panic "scale subresource selector mismatch: expected \"${expected_selector}\", got scale: $scale_json"
    fi

    local spec_replicas=""
    spec_replicas=$(kubectl get cacheruntime $dataset_name -ojsonpath='{@.spec.worker.replicas}')
    if ! grep -q "\"spec\":{\"replicas\":${spec_replicas}}" <<< "$scale_json"; then
        panic "scale subresource spec.replicas mismatch: expected ${spec_replicas}, got scale: $scale_json"
    fi

    # the CR field feeds statusReplicasPath, so comparing the scale response against
    # it would only prove the plumbing; compare both against the pods the selector
    # actually matches - the observed-pod count the HPA relies on
    local current_replicas=""
    current_replicas=$(kubectl get cacheruntime $dataset_name -ojsonpath='{@.status.worker.currentReplicas}')
    local pod_count=""
    pod_count=$(kubectl get pod -l "$expected_selector" --no-headers 2>/dev/null | wc -l | tr -d ' ')
    if [[ -z "$pod_count" ]]; then
        pod_count=0
    fi
    if [[ "$current_replicas" != "$pod_count" ]]; then
        panic "cacheruntime status.worker.currentReplicas ($current_replicas) != selector-matched pod count ($pod_count)"
    fi
    if ! grep -q "\"status\":{\"replicas\":${pod_count}," <<< "$scale_json"; then
        panic "scale subresource status.replicas != selector-matched pod count ${pod_count}, got scale: $scale_json"
    fi
    syslog "Verified scale subresource of cacheruntime $dataset_name (spec.replicas=${spec_replicas}, status.replicas=${pod_count} selector-matched pods, selector=${expected_selector})"
}

function wait_for_tieredstore_conflict() {
    local expected_reason=$1
    local expected_substr=$2
    local target="cacheruntime/$dataset_name"
    local condition='.status.conditions[?(@.type=="TieredStoreSynced")]'
    local reason message uid warnings

    kubectl wait --for=condition=TieredStoreSynced=False "$target" -n default --timeout=120s \
        || panic "TieredStoreSynced condition did not become False (${expected_reason})"
    reason=$(kubectl get "$target" -n default -ojsonpath="{${condition}.reason}") || panic "cannot read TieredStoreSynced reason"
    message=$(kubectl get "$target" -n default -ojsonpath="{${condition}.message}") || panic "cannot read TieredStoreSynced message"
    if [[ "$reason" != "$expected_reason" || "$message" != *"$expected_substr"* ]]; then
        panic "unexpected TieredStoreSynced condition: reason=$reason message=$message"
    fi

    uid=$(kubectl get "$target" -n default -ojsonpath='{.metadata.uid}') || panic "cannot read CacheRuntime UID"
    local deadline=$((SECONDS + 60))
    while true; do
        warnings=$(kubectl get events -n default \
            --field-selector "involvedObject.uid=${uid},type=Warning,reason=${expected_reason}" \
            -ojsonpath='{range .items[*]}{.message}{"\n"}{end}' 2>/dev/null || true)
        grep -Fxq -- "$message" <<< "$warnings" && break
        (( SECONDS < deadline )) || panic "no ${expected_reason} Warning matching TieredStoreSynced condition: $message"
        sleep 2
    done
    syslog "Verified TieredStoreSynced=False (${expected_reason}) and matching event: $message"
}

function verify_tieredstore_drift_warning() {
    syslog "verify tieredStore drift and invalid-spec conditions and events on CacheRuntime"

    # 1. Drift leg: patch worker tieredStore emptyDir quota from 1Gi to 2Gi (preserving high/low)
    kubectl patch cacheruntime "$dataset_name" -n default --type=merge \
        -p '{"spec":{"worker":{"tieredStore":{"levels":[{"emptyDir":{"quota":"2Gi"},"high":"0.8","low":"0.5"}]}}}}' \
        || panic "failed to patch worker tieredStore quota"
    wait_for_tieredstore_conflict RuntimeTieredStoreConflict "sizeLimit spec=2Gi pod=1Gi"

    # 2. Invalid-spec leg: configure multiple storage media on level 0 and confirm RuntimeTieredStoreInvalid without recreate advice
    kubectl patch cacheruntime "$dataset_name" -n default --type=merge \
        -p '{"spec":{"worker":{"tieredStore":{"levels":[{"emptyDir":{"quota":"2Gi"},"hostPath":{"paths":["/mnt/invalid"],"quotas":["2Gi"]},"high":"0.8","low":"0.5"}]}}}}' \
        || panic "failed to patch invalid worker tieredStore"
    wait_for_tieredstore_conflict RuntimeTieredStoreInvalid "only one storage medium can be specified per level"

    # 3. Restore original 1Gi level and wait for TieredStoreSynced to recover to True
    kubectl patch cacheruntime "$dataset_name" -n default --type=merge \
        -p '{"spec":{"worker":{"tieredStore":{"levels":[{"emptyDir":{"quota":"1Gi"},"high":"0.8","low":"0.5"}]}}}}' \
        || panic "failed to restore worker tieredStore"
    kubectl wait --for=condition=TieredStoreSynced=True "cacheruntime/$dataset_name" -n default --timeout=120s \
        || panic "TieredStoreSynced condition did not recover to True after restoring tieredStore"
    syslog "Verified TieredStoreSynced recovered to True"
}

function main() {
    syslog "[TESTCASE $testname STARTS AT $(date)]"
    trap dump_env_and_clean_up EXIT
    setup
    create_dataset
    wait_dataset_bound
    kubectl wait --for=condition=ResourcesSynced=True "cacheruntime/$dataset_name" --timeout=180s || panic "ResourcesSynced did not recover after fixing the override"
    create_reference_dataset
    wait_reference_dataset_bound
    wait_cache_worker_ready

    verify_status_selector
    verify_scale_subresource

    check_dataset_cache_state

    create_job test/gha-e2e/curvine/write_job.yaml $write_job_name
    wait_job_completed $write_job_name
    create_dataload
    wait_dataload_completed "curvine-dataload"
    # verify removing spec.runAfter from a waiting DataLoad releases it without crashing dataset-controller
    verify_dataload_runafter_removed
    wait_cache_client_ready
    create_job test/gha-e2e/curvine/read_job.yaml $read_job_name
    wait_job_completed $read_job_name
    create_job test/gha-e2e/curvine/read_ref_job.yaml $read_ref_job_name
    wait_job_completed $read_ref_job_name

    # verify a partial resources update keeps the template's other requirements
    update_worker_resources_and_verify

    # verify editing the CacheRuntimeClass does not reach the existing CacheRuntime
    verify_runtime_class_edit_not_propagated

    # verify scale-up and scale-down: scale up writes through the scale subresource (the same
    # path an HPA takes), scale down writes spec directly via patch. The write assertions run
    # unconditionally - landing the write needs no spare node - while the pod-count checks are
    # skipped on single-node clusters where anti-affinity prevents scheduling the second pod

    local node_count=""
    node_count=$(kubectl get nodes --no-headers 2>/dev/null | wc -l | tr -d ' ')
    if [[ "$node_count" -ge 2 ]]; then
        scale_worker_and_verify 2 scale true
        scale_worker_and_verify 1 patch true
    else
        syslog "single-node cluster ($node_count node): verifying scale writes only, pod-count checks skipped"
        scale_worker_and_verify 2 scale false
        scale_worker_and_verify 1 patch false
    fi

    # verify tieredStore drift warning event on CacheRuntime
    verify_tieredstore_drift_warning

    # verify deletion and cleanup
    delete_dataset_and_runtime
    wait_runtime_deleted

    syslog "[TESTCASE $testname SUCCEEDED AT $(date)]"
}

main


