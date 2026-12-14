# Example - Accelerate vLLM Inference with Mooncake CacheRuntime and LMCache over RDMA

This example deploys a [Mooncake](https://github.com/kvcache-ai/Mooncake) cache pool with Fluid CacheRuntime and lets multiple vLLM instances share KV Cache through the multi-process (MP) mode of [LMCache](https://github.com/LMCache/LMCache). When requests share a prefix, one instance can reuse the KV Cache that another instance has already computed instead of repeating the prefill, which lowers the time to first token (TTFT).

The cache pool is deployed the same way as in the [Mooncake sample](mooncake_cache_runtime.md). vLLM can also connect to Mooncake directly through `MooncakeStoreConnector`; this example uses LMCache's `LMCacheMPConnector` instead.

```
vLLM container
├── vLLM ── LMCacheMPConnector ── gRPC (localhost) ──► LMCache server (starts with vLLM)
│     └───── CUDA IPC: KV Cache shared on the GPU ─────┘   ├─ L1: CPU memory
│                                                          └─ L2: mooncake_store ──► Mooncake cache pool managed by Fluid
```

After vLLM computes the KV Cache, the LMCache server copies it from the GPU to L1 (CPU memory) in the background and then writes it to Mooncake.

In this example, LMCache and the Mooncake workers transfer data over RDMA. For TCP, see the [TCP version](vllm_lmcache_with_mooncake.md). Both examples use the same resource names, so do not deploy them in the same cluster.

With RDMA, the L2 adapter registers the L1 CPU memory with the NIC in advance, and the Mooncake client registers the buffer set by `local_buffer_size`. The LMCache server copies data between the GPU and L1, so GPUDirect RDMA is not required.

## Prerequisites

Before running this example, make sure that:

1. Fluid with support for the client-less topology (including [#6157](https://github.com/fluid-cloudnative/fluid/pull/6157)) is installed, with CacheRuntime enabled as described in the [Installation Guide](../../userguide/install.md): `--set runtime.cacheruntime.enabled=true`.
2. The cluster has at least two GPU nodes, each with at least one `nvidia.com/gpu` available for a vLLM Pod.
3. The model files are in `/models/Qwen2.5-1.5B-Instruct` on every GPU node.
4. The nodes that run the Mooncake workers and vLLM have RDMA NICs with ports in the `ACTIVE` state, and the nodes can reach each other over RDMA. The device name must be the same on every node; check it with `rdma link show`. This example uses `rxe0`.
5. The cluster allows Pods to run in privileged mode and to mount `/dev/infiniband` using a `hostPath` volume.
6. A machine that can build linux/amd64 images has a checkout of the Fluid source that includes [#6257](https://github.com/fluid-cloudnative/fluid/pull/6257) (step 1 uses its `samples/mooncake/docker/requirements.txt`). Building the vLLM image takes about 20 minutes.
7. This example assumes the `default` namespace, the cluster domain `cluster.local`, and linux/amd64 nodes.

## Overview

The workflow consists of the following steps:

1. Prepare the Mooncake image with RDMA support
2. Prepare the vLLM image with LMCache
3. Define the Dataset
4. Define the CacheRuntimeClass for Mooncake
5. Create the CacheRuntime with 1 master and 2 workers
6. Verify that the resources are ready
7. Deploy vLLM instances A and B
8. Verify that B reuses the KV Cache written by A

vLLM reaches the cache pool directly through LMCache, so it does not need to mount the Dataset's PVC.

## Step 1: Prepare the Mooncake Image with RDMA Support

The Mooncake version in the cache pool and in the vLLM image must match. This example uses `0.3.13.post1`.

From the root of the Fluid repository, use [uv](https://github.com/astral-sh/uv) to regenerate `requirements.txt` in [samples/mooncake/docker](../../../../samples/mooncake/docker): keep the existing CUDA runtime version, resolve the dependencies for Python 3.12 on linux/amd64 with hashes, and replace the original file only if everything succeeds.

```shell
$ FLUID_ROOT="$PWD"
$ cd "$FLUID_ROOT/samples/mooncake/docker"
$ sed -e '/^$/q' \
      -e 's/ Mooncake 0\.3\.12\.post1 only$//' \
      -e 's|^# publishes linux/amd64 wheels, so build|# Build|' \
      requirements.txt > requirements.txt.new &&
    printf 'mooncake-transfer-engine-non-cuda==0.3.13.post1\nnvidia-cuda-runtime-cu12==12.8.90\n' \
      | uv pip compile - --python-version 3.12 \
          --python-platform x86_64-manylinux_2_28 --generate-hashes \
          --only-binary :all: --no-header >> requirements.txt.new &&
    mv requirements.txt.new requirements.txt
$ grep '^mooncake' requirements.txt
```

Check that `grep` prints `mooncake-transfer-engine-non-cuda==0.3.13.post1`. Then set `REGISTRY` to an image registry that the cluster can pull from, and build the base image first:

```shell
$ REGISTRY='registry.example.com/your-project'
$ BASE_IMAGE="$REGISTRY/mooncake-store:0.3.13.post1"
$ docker build --platform linux/amd64 -t "$BASE_IMAGE" .
```

The upstream entrypoint script hard-codes TCP. The `sed` command below makes it read the environment variables `MC_PROTOCOL` and `MC_DEVICE_NAMES`, and the Dockerfile installs the RDMA user-space libraries on top of the base image. Build and push the RDMA image:

```shell
$ mkdir -p "$FLUID_ROOT/mooncake-rdma" && cd "$FLUID_ROOT/mooncake-rdma"
$ sed 's/--protocol=tcp \\/--protocol="${MC_PROTOCOL:-tcp}" --device_names="${MC_DEVICE_NAMES:-}" \\/' \
    "$FLUID_ROOT/samples/mooncake/docker/custom-entrypoint.sh" > custom-entrypoint.sh
$ cat<<'EOF' >Dockerfile
ARG BASE_IMAGE
FROM ${BASE_IMAGE}
USER root
RUN apt-get update && apt-get install -y --no-install-recommends ibverbs-providers ibverbs-utils rdma-core \
    && rm -rf /var/lib/apt/lists/*
COPY custom-entrypoint.sh /custom-entrypoint.sh
RUN chmod +x /custom-entrypoint.sh
USER 10001
EOF
$ export MOONCAKE_IMAGE="$REGISTRY/mooncake-store:0.3.13.post1-rdma"
$ docker build --platform linux/amd64 --build-arg BASE_IMAGE="$BASE_IMAGE" -t "$MOONCAKE_IMAGE" .
$ docker push "$MOONCAKE_IMAGE"
```

## Step 2: Prepare the vLLM Image

Mooncake and LMCache have to be built from source: the Mooncake pip package ships neither the headers nor `libmooncake_store`, and the LMCache package on PyPI does not include the Mooncake L2 extension `lmcache.lmcache_mooncake`. Build on top of the official vLLM image:

```shell
$ mkdir -p "$FLUID_ROOT/vllm-lmcache" && cd "$FLUID_ROOT/vllm-lmcache"
$ cat<<'EOF' >Dockerfile
FROM vllm/vllm-openai:v0.33.0

# Must match the Mooncake version of the cache pool
ARG MOONCAKE_REF=v0.3.13.post1
ARG LMCACHE_REF=v0.5.9
# RTX 4090 Laptop (Ada) in the test; set it to the compute capability of your GPU
ARG TORCH_CUDA_ARCH_LIST=8.9

RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      build-essential cmake ninja-build git wget unzip pkg-config patchelf \
      libibverbs-dev libgoogle-glog-dev libgflags-dev libjsoncpp-dev libunwind-dev \
      libnuma-dev libpython3-dev libboost-all-dev libssl-dev libgrpc-dev libgrpc++-dev \
      libprotobuf-dev protobuf-compiler-grpc libyaml-cpp-dev libcurl4-openssl-dev \
      libhiredis-dev liburing-dev libjemalloc-dev libmsgpack-dev libzmq3-dev \
      libzstd-dev libasio-dev libxxhash-dev \
    && rm -rf /var/lib/apt/lists/*

# Mooncake: only the mooncake_store shared library is needed
RUN git clone --depth 1 --branch ${MOONCAKE_REF} --recurse-submodules --shallow-submodules \
      https://github.com/kvcache-ai/Mooncake.git /opt/Mooncake \
    && cmake -S /opt/Mooncake -B /opt/Mooncake/build -G Ninja \
      -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=ON -DUSE_CUDA=OFF \
      -DBUILD_UNIT_TESTS=OFF -DBUILD_EXAMPLES=OFF -DBUILD_BENCHMARK=OFF \
      -DWITH_STORE_RUST=OFF -DWITH_RUST_EXAMPLE=OFF -DENABLE_DEBUG_SYMBOLS=OFF \
    && cmake --build /opt/Mooncake/build --target mooncake_store -j"$(nproc)"

RUN mkdir -p /usr/local/lib/mooncake \
    && cp /opt/Mooncake/build/mooncake-store/src/libmooncake_store.so \
          /opt/Mooncake/build/mooncake-transfer-engine/src/libtransfer_engine.so \
          /opt/Mooncake/build/mooncake-common/src/libmooncake_common.so \
          /opt/Mooncake/build/mooncake-common/libasio.so /usr/local/lib/mooncake/ \
    && echo /usr/local/lib/mooncake > /etc/ld.so.conf.d/mooncake.conf && ldconfig

# Build LMCache with the Mooncake L2 extension against the PyTorch version in this image
ARG MC=/opt/Mooncake
ARG YLT=/opt/Mooncake/build/_deps/yalantinglibs-src/include
RUN pip install --no-cache-dir "grpcio-tools==1.78.0" \
    && git clone --depth 1 --branch ${LMCACHE_REF} https://github.com/LMCache/LMCache.git /opt/LMCache \
    && cd /opt/LMCache \
    && BUILD_MOONCAKE=1 \
       MOONCAKE_INCLUDE_DIR="${MC}/mooncake-store/include;${MC}/mooncake-store/include/cachelib_memory_allocator;${MC}/mooncake-store/include/cachelib_memory_allocator/include;${MC}/mooncake-store/include/cachelib_memory_allocator/fake_include;${MC}/mooncake-transfer-engine/include;${MC}/mooncake-common/include;${MC}/mooncake-common/etcd;${MC}/mooncake-common/k8s-lease;${YLT};${YLT}/ylt/standalone;${YLT}/ylt/thirdparty;/usr/include/jsoncpp" \
       MOONCAKE_LIB_DIR=/usr/local/lib/mooncake \
       CPPFLAGS="-DASIO_DYN_LINK -DASIO_SEPARATE_COMPILATION -DCONFIG_ERDMA -DGFLAGS_IS_A_DLL=0 -DGLOG_CUSTOM_PREFIX_SUPPORT -DGLOG_USE_GLOG_EXPORT -DMOONCAKE_HAVE_NVME_URING_CMD=1 -DUSE_HTTP -DUSE_TCP -DUSE_URING -DWITH_METRICS -DYLT_ENABLE_DL -DYLT_ENABLE_IBV" \
       CPATH=/usr/local/lib/python3.12/dist-packages/nvidia/cu13/include \
       NVCC_APPEND_FLAGS="-I/usr/local/lib/python3.12/dist-packages/nvidia/cu13/include" \
       TORCH_CUDA_ARCH_LIST="${TORCH_CUDA_ARCH_LIST}" MAX_JOBS=16 \
       SETUPTOOLS_SCM_PRETEND_VERSION_FOR_LMCACHE=${LMCACHE_REF#v} \
       pip install --no-cache-dir --no-deps --no-build-isolation -v . \
    && cd / && python3 -c "import lmcache.lmcache_mooncake, lmcache.cuda_ops; print('lmcache extensions OK')"
EOF
$ export VLLM_IMAGE="$REGISTRY/vllm-lmcache-mp:v0.33.0"
$ docker build --platform linux/amd64 -t "$VLLM_IMAGE" .
$ docker push "$VLLM_IMAGE"
```

**Key fields**

- `MOONCAKE_REF`: must match the Mooncake version in step 1.
- `TORCH_CUDA_ARCH_LIST`: the compute capability of the target GPU, for example `8.9` for Ada.
- `MOONCAKE_INCLUDE_DIR` and `CPPFLAGS`: when building the LMCache extension, use the same include paths and preprocessor definitions that were used to build Mooncake (see `build.ninja`). A mismatch can change the layout of the C++ classes.
- `CPATH` and `NVCC_APPEND_FLAGS`: `/usr/local/cuda` in the image lacks `cusparse.h`, so the CUDA headers installed by pip are used instead.

## Step 3: Define the Dataset

Keep the manifests and scripts from here on in the `vllm-lmcache` directory created in step 2. Mooncake has no underlying storage, so `mountPoint` is only a placeholder:

```shell
$ cat<<EOF >dataset.yaml
apiVersion: data.fluid.io/v1alpha1
kind: Dataset
metadata:
  name: mooncake-kvcache
spec:
  placement: Shared
  accessModes:
    - ReadWriteMany
  mounts:
    - name: kvcache
      mountPoint: "mooncakefs:///"
EOF
$ kubectl create -f dataset.yaml
```

## Step 4: Define the CacheRuntimeClass

Define the master and worker topology of Mooncake:

```shell
$ cat<<EOF >runtimeclass.yaml
apiVersion: data.fluid.io/v1alpha1
kind: CacheRuntimeClass
metadata:
  name: mooncake-kvcache
fileSystemType: mooncakefs
topology:
  master:
    service:
      headless: {}
    executionEntries:
      reportSummary:
        command: ["bash", "-c", "/reportSummary.sh"]
        timeout: 30
    template:
      spec:
        containers:
          - name: master
            image: $MOONCAKE_IMAGE
            command: ["/custom-entrypoint.sh"]
            args: ["master", "start"]
            env:
              - name: POD_NAME
                valueFrom:
                  fieldRef:
                    fieldPath: metadata.name
            ports:
              - containerPort: 50051
                name: rpc
              - containerPort: 8080
                name: metadata
              - containerPort: 9003
                name: metrics
            readinessProbe:
              tcpSocket:
                port: 50051
              initialDelaySeconds: 10
              periodSeconds: 5
  worker:
    service:
      headless: {}
    template:
      spec:
        containers:
          - name: worker
            image: $MOONCAKE_IMAGE
            command: ["/custom-entrypoint.sh"]
            args: ["worker", "start"]
            env:
              - name: POD_NAME
                valueFrom:
                  fieldRef:
                    fieldPath: metadata.name
              - name: MC_PROTOCOL
                value: rdma
              - name: MC_DEVICE_NAMES
                value: rxe0
            ports:
              - containerPort: 50052
                name: rpc
              - containerPort: 9300
                name: http
            readinessProbe:
              tcpSocket:
                port: 50052
              initialDelaySeconds: 5
              periodSeconds: 5
            resources:
              requests:
                cpu: "1"
                memory: 5Gi
              limits:
                memory: 6Gi
            securityContext:
              privileged: true
              runAsUser: 0
            volumeMounts:
              - name: infiniband
                mountPath: /dev/infiniband
        volumes:
          - name: infiniband
            hostPath:
              path: /dev/infiniband
EOF
$ kubectl create -f runtimeclass.yaml
```

**Key fields**

- `topology.master`: runs `mooncake_master`. Port `50051` serves RPC, `8080` serves HTTP metadata, and `9003` serves metrics.
- `topology.master.executionEntries.reportSummary`: Fluid calls it to query the cache usage and writes the result into the Dataset status.
- `topology.worker`: runs `mooncake_client`, which provides a storage segment from its own process memory. `50052` is its RPC port and is used here for the readiness probe. The KV Cache itself is read and written by the Mooncake Transfer Engine over RDMA.
- `service.headless`: creates headless services for the master and workers. LMCache connects to the cache pool through the DNS name of the master Pod.
- `MC_PROTOCOL` and `MC_DEVICE_NAMES`: read by the entrypoint script modified in step 1 to set the transport protocol and the RDMA device name. Use the actual device name on the worker nodes.
- `securityContext`: the worker runs as root in privileged mode. This gives it `CAP_IPC_LOCK` and access to the `uverbs*` devices under the mounted `/dev/infiniband`, so it can call `ibv_reg_mr` to register its storage segment.
- `resources.limits.memory`: the memory limit of the worker. It must be larger than the segment `quota`.

## Step 5: Create the CacheRuntime

Create a CacheRuntime with the same name as the Dataset, with 1 master and 2 workers:

```shell
$ cat<<EOF >runtime.yaml
apiVersion: data.fluid.io/v1alpha1
kind: CacheRuntime
metadata:
  name: mooncake-kvcache
spec:
  runtimeClassName: mooncake-kvcache
  master:
    replicas: 1
  worker:
    replicas: 2
    tieredStore:
      levels:
        - emptyDir:
            quota: 4Gi
          high: "0.8"
          low: "0.5"
EOF
$ kubectl create -f runtime.yaml
```

**Key fields**

- `runtimeClassName`: refers to the CacheRuntimeClass defined in step 4.
- `worker.replicas`: the number of workers. Each worker provides one storage segment.
- `worker.tieredStore.levels[0].emptyDir.quota`: the size of each storage segment. The 2 workers provide 4 GiB each, 8 GiB in total.
- If only some nodes have RDMA NICs, use `spec.worker.nodeSelector` to schedule the workers onto them, and set a matching `nodeSelector` for vLLM.

## Step 6: Verify That the Resources Are Ready

Before deploying vLLM, check that the master and both workers are `1/1 Running`, the Dataset is `Bound`, and `CACHE CAPACITY` is `8.00GiB`:

```shell
# Check the master and workers
$ kubectl get pods -l cacheruntime.fluid.io/name=mooncake-kvcache -o wide
NAME                        READY   STATUS    RESTARTS   AGE   IP            NODE
mooncake-kvcache-master-0   1/1     Running   0          2m    10.244.1.10   node-2
mooncake-kvcache-worker-0   1/1     Running   0          2m    10.244.1.11   node-2
mooncake-kvcache-worker-1   1/1     Running   0          2m    10.244.2.12   node-1

# Check the Dataset status
$ kubectl get dataset mooncake-kvcache
NAME               UFS TOTAL SIZE   CACHED   CACHE CAPACITY   CACHED PERCENTAGE   PHASE   AGE
mooncake-kvcache   8.00GiB          0B       8.00GiB          0.0                 Bound   2m
```

A `CACHE CAPACITY` of `8.00GiB` means that both storage segments are mounted. Then check the worker logs to confirm that the RDMA device has been initialized:

```shell
$ for i in 0 1; do kubectl logs mooncake-kvcache-worker-$i | grep 'RDMA device:'; done
... rdma_context.cpp:290] RDMA device: rxe0, LID: 0, GID: (GID_Index 1) ...
... rdma_context.cpp:290] RDMA device: rxe0, LID: 0, GID: (GID_Index 1) ...
```

## Step 7: Deploy the vLLM Instances

A and B share one template; `NAME` and `VLLM_IMAGE` are substituted at deployment time. Quoting the heredoc delimiter (`'EOF'`) keeps the backslashes and variable references in the manifest as they are. Kubernetes expands references such as `$(POD_IP)` when it starts the container:

```shell
$ cat<<'EOF' >vllm.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: NAME
spec:
  replicas: 1
  selector:
    matchLabels:
      app: NAME
  template:
    metadata:
      labels:
        app: NAME
        demo: lmcache-vllm
    spec:
      enableServiceLinks: false
      affinity:
        podAntiAffinity:
          requiredDuringSchedulingIgnoredDuringExecution:
            - labelSelector:
                matchLabels:
                  demo: lmcache-vllm
              topologyKey: kubernetes.io/hostname
      containers:
        - name: vllm
          image: VLLM_IMAGE
          command: ["vllm", "serve"]
          args:
            - /models/Qwen2.5-1.5B-Instruct
            - --served-model-name=qwen
            - --port=8000
            - --max-model-len=8192
            - --gpu-memory-utilization=0.35
            - --kv-transfer-config=$(KV_TRANSFER_CONFIG)
          env:
            - name: POD_IP
              valueFrom:
                fieldRef:
                  fieldPath: status.podIP
            # L2 of LMCache: the Mooncake cache pool managed by Fluid.
            # The quotes are escaped because this JSON is embedded in KV_TRANSFER_CONFIG below.
            - name: L2_ADAPTER
              value: >-
                {\"type\": \"mooncake_store\",
                \"local_hostname\": \"$(POD_IP)\",
                \"metadata_server\": \"http://mooncake-kvcache-master-0.svc-mooncake-kvcache-master.default.svc.cluster.local:8080/metadata\",
                \"master_server_addr\": \"mooncake-kvcache-master-0.svc-mooncake-kvcache-master.default.svc.cluster.local:50051\",
                \"protocol\": \"rdma\",
                \"rdma_devices\": \"rxe0\",
                \"global_segment_size\": \"0\",
                \"local_buffer_size\": \"1073741824\"}
            - name: KV_TRANSFER_CONFIG
              value: >-
                {"kv_connector": "LMCacheMPConnector", "kv_role": "kv_both",
                "kv_connector_extra_config": {
                "lmcache.mp.autostart": true,
                "lmcache.mp.autostart.server_args": "--l1-size-gb 2 --eviction-policy LRU --chunk-size 256 --l2-adapter '$(L2_ADAPTER)'"}}
            # vLLM's /metrics includes the external prefix cache hit counters
            - name: PROMETHEUS_MULTIPROC_DIR
              value: /tmp/prometheus-multiproc
          # Access the RDMA device and register L1 memory with the NIC
          securityContext:
            privileged: true
          ports:
            - containerPort: 8000
          readinessProbe:
            httpGet:
              path: /health
              port: 8000
            periodSeconds: 5
            failureThreshold: 120
          resources:
            requests:
              cpu: "2"
              memory: 6Gi
            limits:
              nvidia.com/gpu: 1
              memory: 12Gi
          volumeMounts:
            - name: models
              mountPath: /models
              readOnly: true
            - name: shm
              mountPath: /dev/shm
            - name: prometheus-multiproc
              mountPath: /tmp/prometheus-multiproc
            - name: infiniband
              mountPath: /dev/infiniband
      volumes:
        - name: models
          hostPath:
            path: /models
        - name: shm
          emptyDir:
            medium: Memory
            sizeLimit: 2Gi
        - name: prometheus-multiproc
          emptyDir: {}
        - name: infiniband
          hostPath:
            path: /dev/infiniband
---
apiVersion: v1
kind: Service
metadata:
  name: NAME
spec:
  selector:
    app: NAME
  ports:
    - port: 8000
EOF
```

Deploy A first, then B once A is ready. If A cannot be created or does not become ready, the loop stops:

```shell
$ for name in vllm-a vllm-b; do
    sed -e "s/NAME/$name/g" -e "s#VLLM_IMAGE#$VLLM_IMAGE#" vllm.yaml | kubectl create -f - &&
    kubectl rollout status deploy/$name --timeout=20m || break
  done
```

**Key fields**

- `kv_connector: LMCacheMPConnector`: uses the MP mode of LMCache.
- `kv_role: kv_both`: the instance both writes to and reads from the cache pool.
- `lmcache.mp.autostart: true`: starts the LMCache server inside the vLLM container.
- `lmcache.mp.autostart.server_args`: the arguments of the LMCache server.
  - `--l1-size-gb 2 --eviction-policy LRU`: L1 uses 2 GiB of CPU memory with LRU eviction. The two arguments must be set together.
  - `--chunk-size 256`: the KV Cache is split into chunks of 256 tokens.
  - `--l2-adapter`: the L2 configuration, taken from `L2_ADAPTER`.
- `L2_ADAPTER`: `type` selects the Mooncake adapter; the address, protocol, device name and buffer parameters are passed to Mooncake's `setup_internal()`.
  - `local_hostname`: the IP of the vLLM Pod.
  - `metadata_server` and `master_server_addr`: the address of the master Pod. Change them if your namespace or cluster domain differs.
  - `global_segment_size: "0"`: vLLM contributes no memory to the cache pool; all capacity comes from the workers.
  - `protocol: "rdma"` and `rdma_devices`: transfer over RDMA. Use the actual device name on the vLLM nodes.
- `securityContext.privileged` and the `/dev/infiniband` mount: let the Mooncake client in vLLM access the RDMA device and register the L1 memory and the local buffer.
- `podAntiAffinity`: schedules A and B onto different nodes.

## Step 8: Verify Cross-Instance KV Cache Reuse

First, check that B has loaded the LMCache connector, that the Mooncake client has initialized the RDMA device, and that the L2 adapter has L1 memory pre-registration enabled:

```shell
$ kubectl logs deploy/vllm-b | grep -m1 'Using external LMCacheMPConnector'
... Using external LMCacheMPConnector from lmcache.integration.vllm.lmcache_mp_connector ...
$ kubectl logs deploy/vllm-b | grep -E 'RDMA device:|Created Mooncake Store L2 adapter'
... rdma_context.cpp:290] RDMA device: rxe0, LID: 0, GID: (GID_Index 1) ...
... Created Mooncake Store L2 adapter (workers=4, per_op_workers=None, preregister_l1_memory=True) ...
```

The test script sends one short warm-up request to each instance, then measures the TTFT of the following three requests in sequence:

1. Send a prefix of about 3,500 words to A. After A computes the KV Cache for the prefix, LMCache writes it to the cache pool.
2. Send the same prefix to B. B should read the KV Cache from the cache pool.
3. Send a new prefix of the same length to B as the control.

```shell
$ cat<<'EOF' >ttft_test.py
import json, random, sys, time, urllib.request

URL_A, URL_B = sys.argv[1], sys.argv[2]
WAIT_S = float(sys.argv[3]) if len(sys.argv) > 3 else 2.0

def long_prefix(seed, words=3500):
    rng = random.Random(seed)
    vocab = ["cache", "kernel", "tensor", "storage", "cluster", "node", "worker", "master",
             "prefix", "token", "memory", "segment", "replica", "network", "latency"]
    return f"Document #{seed}:\n" + " ".join(rng.choice(vocab) for _ in range(words)) + "\n\n"

def ttft(url, prompt):
    req = urllib.request.Request(
        f"{url}/v1/completions",
        data=json.dumps({"model": "qwen", "prompt": prompt, "max_tokens": 1,
                         "temperature": 0, "stream": True}).encode(),
        headers={"Content-Type": "application/json"})
    start = time.perf_counter()
    with urllib.request.urlopen(req, timeout=120) as resp:
        for line in resp:
            if not line.startswith(b"data: ") or line.strip() == b"data: [DONE]":
                continue
            chunk = json.loads(line[len(b"data: "):])
            if "error" in chunk:
                raise RuntimeError(chunk["error"])
            if chunk.get("choices"):
                return (time.perf_counter() - start) * 1000
    raise RuntimeError(f"no token received from {url}")

for u in (URL_A, URL_B):
    ttft(u, "hello")

seed = random.randint(0, 10**9)
shared, fresh = long_prefix(seed), long_prefix(seed + 1)
rows = [
    ("1. shared prefix -> A", URL_A, shared + "Question: summarize."),
    ("2. shared prefix -> B (expected hit)", URL_B, shared + "Question: count words."),
    ("3. fresh prefix  -> B (control)", URL_B, fresh + "Question: count words."),
]
for i, (name, url, prompt) in enumerate(rows):
    print(f"{name:<38} TTFT = {ttft(url, prompt):8.1f} ms")
    if i == 0:
        time.sleep(WAIT_S)
EOF
```

Run the script in A's container. The last argument is the number of seconds to wait after the first request, which gives LMCache time to finish the asynchronous write:

```shell
$ kubectl exec -i deploy/vllm-a -- python3 - http://vllm-a:8000 http://vllm-b:8000 2 < ttft_test.py
1. shared prefix -> A                  TTFT =    219.1 ms
2. shared prefix -> B (expected hit)   TTFT =    159.8 ms
3. fresh prefix  -> B (control)        TTFT =    216.4 ms
```

TTFT varies from run to run. To verify reuse, check how many tokens B retrieved from L2. The LMCache server metrics are only available at `127.0.0.1:8080` inside the vLLM Pod:

```shell
$ kubectl exec deploy/vllm-b -- python3 -c \
    "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:8080/metrics').read().decode())" \
    | grep -E '^lmcache_mp_lookup_hit_l[12]_tokens'
lmcache_mp_lookup_hit_l1_tokens_total{cache_salt="",model_name="/models/Qwen2.5-1.5B-Instruct"} 0.0
lmcache_mp_lookup_hit_l2_tokens_total{cache_salt="",model_name="/models/Qwen2.5-1.5B-Instruct"} 3328.0
```

B has no L1 hits and 3,328 L2 hit tokens, which means it read the 13 chunks (256 tokens each) that A wrote to Mooncake. The counters are cumulative. For each new run, subtract the value before the run from the value after it.

vLLM prints its statistics about every 10 seconds. Wait a moment, then check B's external prefix cache hit rate:

```shell
$ kubectl logs deploy/vllm-b | grep 'External prefix cache hit rate' | tail -1
... Prefix cache hit rate: 0.0%, External prefix cache hit rate: 47.3%
```

The test ran on a single-host kind cluster: the two worker nodes shared one RTX 4090 Laptop GPU and one Soft-RoCE device `rxe0` (RDMA emulated on the CPU by the `rdma_rxe` kernel module), with Qwen2.5-1.5B-Instruct. Over 100 rounds, the average TTFT was 188.1 ms for A's first request, 141.8 ms for the hit on B, and 187.3 ms for the control on B. B's external prefix cache hit rate was 47.3%.

On the same machine, the mean TTFT of B's cache-hit request was 84.5 ms over TCP and 141.8 ms over Soft-RoCE. These results only show that the RDMA path works; the performance of hardware RDMA NICs has to be measured separately.

Finally, check the cache pool usage. Fluid runs `reportSummary` periodically, so the Dataset status is updated about 1 minute after the write:

```shell
$ kubectl get dataset mooncake-kvcache
NAME               UFS TOTAL SIZE   CACHED      CACHE CAPACITY   CACHED PERCENTAGE   PHASE
mooncake-kvcache   8.00GiB          182.00MiB   8.00GiB          2.2                 Bound
```

`182.00MiB` is the usage after one round on an empty cache pool: each of the two long prefixes takes 13 chunks of about 7 MiB. The usage keeps growing if you run the test again.

## FAQ

### vLLM logs show `vLLM lacks on_kv_cache_ready`

vLLM v0.33.0 does not have this callback yet, so LMCache 0.5.9 falls back to the old way of registering the KV Cache. Step 8 verifies that cross-instance reuse works, so the message can be ignored.

### LMCache server metrics cannot be scraped from the cluster

The HTTP server started by `lmcache.mp.autostart` listens only on `127.0.0.1` and does not support `--http-host`, so Prometheus in the cluster cannot scrape its `/metrics`. Query it inside the vLLM Pod as shown in step 8.

vLLM's own `/metrics` (port 8000) exposes `vllm:external_prefix_cache_hits_total` and `vllm:external_prefix_cache_queries_total`; their ratio is the external KV Cache hit rate.

### KV Cache is not written to the cache pool and the client reports `invalid rpc arg`

This usually means that the Mooncake versions in the cache pool and in vLLM differ. Check that `mooncake-transfer-engine-non-cuda` in step 1 is `0.3.13.post1` and that `MOONCAKE_REF` in step 2 is `v0.3.13.post1`. After changing the image in the CacheRuntimeClass, delete and recreate the CacheRuntime for the change to take effect.

### `RDMA device:` does not appear in the worker or vLLM logs

First, make sure that `/dev/infiniband/uverbs*` exists on the node, then check the device from inside the worker container. The port state should be `PORT_ACTIVE`:

```shell
$ kubectl exec mooncake-kvcache-worker-0 -- ibv_devinfo
```

Then set the worker's `MC_DEVICE_NAMES` and vLLM's `rdma_devices` according to the output of `rdma link show`. Note that `rdma_devices` must be set in `L2_ADAPTER`; `device_name` has no effect.

### Connections fail on RoCE NICs

Mooncake selects the GID index automatically; the log shows `Find best gid index`. If it picks the wrong one, set the GID index with the environment variable `MC_GID_INDEX` in both the workers and vLLM. On NICs with multiple ports, set the port with `MC_IB_PORT`.

### Logs show `ibv_reg_mr` failures

Registering memory requires `CAP_IPC_LOCK` or a large enough locked-memory limit (`ulimit -l`). In this example each worker registers a 4 GiB storage segment, and each vLLM Pod registers 2 GiB of L1 plus a 1 GiB local buffer. `privileged: true` already grants `CAP_IPC_LOCK`; without privileged mode, add the capability to the container or raise the locked-memory limit. The container memory limit is a separate setting, and raising it does not help.

## Cleanup

Delete vLLM, the CacheRuntime, the CacheRuntimeClass and the Dataset, in that order:

```shell
$ for name in vllm-b vllm-a; do sed -e "s/NAME/$name/g" -e "s#VLLM_IMAGE#$VLLM_IMAGE#" vllm.yaml | kubectl delete -f -; done
$ kubectl delete -f runtime.yaml
$ kubectl delete -f runtimeclass.yaml
$ kubectl delete -f dataset.yaml
```
