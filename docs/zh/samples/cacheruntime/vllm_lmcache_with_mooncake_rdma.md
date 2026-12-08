# 示例 - 使用 Mooncake CacheRuntime 和 LMCache 通过 RDMA 加速 vLLM 推理

本示例使用 Fluid CacheRuntime 部署 [Mooncake](https://github.com/kvcache-ai/Mooncake) 缓存池，让多个 vLLM 实例通过 [LMCache](https://github.com/LMCache/LMCache) 的多进程（MP）模式共享 KV Cache。请求前缀相同时，一个实例可以直接复用另一个实例算好的 KV Cache，省去重复的预填充（prefill），从而降低首 token 延迟（TTFT）。

缓存池的部署方式与 [Mooncake 示例](mooncake_cache_runtime.md) 相同。vLLM 也可以通过 `MooncakeStoreConnector` 直接连接 Mooncake，本例改用 LMCache 的 `LMCacheMPConnector`。

```
vLLM 容器
├── vLLM ── LMCacheMPConnector ──gRPC（localhost）──► LMCache server（随 vLLM 自动启动）
│     └──────── CUDA IPC 共享 GPU 上的 KV Cache ──────┘   ├─ L1：CPU 内存
│                                                         └─ L2：mooncake_store ──► Fluid 管理的 Mooncake 缓存池
```

vLLM 算出 KV Cache 后，LMCache server 在后台把它从 GPU 拷到 L1（CPU 内存），再写入 Mooncake。

本例中 LMCache 与 Mooncake worker 之间通过 RDMA 传输数据，TCP 的部署方式见 [TCP 版](vllm_lmcache_with_mooncake.md)。两篇示例的资源名称相同，不要部署在同一个集群中。

使用 RDMA 时，L2 适配器会预先把 L1 的 CPU 内存注册到网卡，Mooncake 客户端也会注册 `local_buffer_size` 指定的缓冲区。GPU 与 L1 之间的拷贝由 LMCache server 完成，因此不需要 GPUDirect RDMA。

## 前提条件

运行本示例前，请确保：

1. 已安装支持无 client 拓扑的 Fluid（需包含 [#6157](https://github.com/fluid-cloudnative/fluid/pull/6157)），并按[安装文档](../../userguide/install.md)开启 CacheRuntime：`--set runtime.cacheruntime.enabled=true`。
2. 集群中至少有两个 GPU 节点，每个节点有 1 个可用的 `nvidia.com/gpu`。
3. 各 GPU 节点的 `/models/Qwen2.5-1.5B-Instruct` 目录下已放好模型文件。
4. 运行 Mooncake worker 和 vLLM 的节点都有 RDMA 网卡，端口状态为 `ACTIVE`，节点之间 RDMA 网络互通。各节点上的设备名需要一致，可用 `rdma link show` 查看，本例为 `rxe0`。
5. 集群允许 Pod 以特权模式运行，并允许通过 hostPath 挂载 `/dev/infiniband`。
6. 有一台能构建 linux/amd64 镜像的机器，并已检出包含 [#6257](https://github.com/fluid-cloudnative/fluid/pull/6257) 的 Fluid 源码（步骤 1 要用到其中的 `samples/mooncake/docker/requirements.txt`）。构建 vLLM 镜像约需 20 分钟。
7. 本例假设资源部署在 `default` 命名空间，集群域名为 `cluster.local`，节点架构为 linux/amd64。

## 概览

完整流程包含以下步骤：

1. 准备支持 RDMA 的 Mooncake 镜像
2. 准备包含 LMCache 的 vLLM 镜像
3. 定义 Dataset
4. 定义 Mooncake 的 CacheRuntimeClass
5. 创建 CacheRuntime，启动 1 个 master 和 2 个 worker
6. 验证资源就绪
7. 部署 vLLM 实例 A 和 B
8. 验证 B 能复用 A 写入的 KV Cache

vLLM 通过 LMCache 直接访问缓存池，不需要挂载 Dataset 对应的 PVC。

## 步骤 1：准备支持 RDMA 的 Mooncake 镜像

缓存池和 vLLM 镜像里的 Mooncake 版本必须一致，本例使用 `0.3.13.post1`。

在 Fluid 仓库根目录下，用 [uv](https://github.com/astral-sh/uv) 重新生成 [samples/mooncake/docker](../../../../samples/mooncake/docker) 中的 `requirements.txt`：保留原有的 CUDA 运行库版本，按 Python 3.12 和 linux/amd64 解析依赖并生成哈希，全部成功后再替换原文件。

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

确认 `grep` 输出的是 `mooncake-transfer-engine-non-cuda==0.3.13.post1`，然后把 `REGISTRY` 设为集群能拉取的镜像仓库，先构建基础镜像：

```shell
$ REGISTRY='registry.example.com/your-project'
$ BASE_IMAGE="$REGISTRY/mooncake-store:0.3.13.post1"
$ docker build --platform linux/amd64 -t "$BASE_IMAGE" .
```

上游的启动脚本把协议固定为 TCP。下面用 `sed` 把它改为读取环境变量 `MC_PROTOCOL` 和 `MC_DEVICE_NAMES`，再在基础镜像上安装 RDMA 用户态库，构建并推送 RDMA 镜像：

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

## 步骤 2：准备 vLLM 镜像

本例需要从源码编译 Mooncake 和 LMCache：Mooncake 的 pip 包不带头文件和 `libmooncake_store`，LMCache 的 PyPI 包不带 Mooncake L2 扩展 `lmcache.lmcache_mooncake`。在官方 vLLM 镜像的基础上构建：

```shell
$ mkdir -p "$FLUID_ROOT/vllm-lmcache" && cd "$FLUID_ROOT/vllm-lmcache"
$ cat<<'EOF' >Dockerfile
FROM vllm/vllm-openai:v0.33.0

# 与缓存池的 Mooncake 版本保持一致
ARG MOONCAKE_REF=v0.3.13.post1
ARG LMCACHE_REF=v0.5.9
# 实验使用 RTX 4090 Laptop（Ada），按目标 GPU 的计算能力调整
ARG TORCH_CUDA_ARCH_LIST=8.9

RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      build-essential cmake ninja-build git wget unzip pkg-config patchelf \
      libibverbs-dev libgoogle-glog-dev libgflags-dev libjsoncpp-dev libunwind-dev \
      libnuma-dev libpython3-dev libboost-all-dev libssl-dev libgrpc-dev libgrpc++-dev \
      libprotobuf-dev protobuf-compiler-grpc libyaml-cpp-dev libcurl4-openssl-dev \
      libhiredis-dev liburing-dev libjemalloc-dev libmsgpack-dev libzmq3-dev \
      libzstd-dev libasio-dev libxxhash-dev \
    && rm -rf /var/lib/apt/lists/*

# Mooncake：只需要 mooncake_store 动态库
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

# LMCache：带 Mooncake L2 扩展，按镜像中的 torch 编译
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

**关键字段说明**

- `MOONCAKE_REF`：需要与步骤 1 的 Mooncake 版本一致。
- `TORCH_CUDA_ARCH_LIST`：按目标 GPU 的计算能力设置，例如 Ada 架构为 `8.9`。
- `MOONCAKE_INCLUDE_DIR` 和 `CPPFLAGS`：照搬 Mooncake 编译时（见 `build.ninja`）使用的头文件路径和编译宏。两边不一致时，C++ 类的内存布局会对不上。
- `CPATH` 和 `NVCC_APPEND_FLAGS`：镜像的 `/usr/local/cuda` 中缺少 `cusparse.h`，改用 pip 安装的 CUDA 头文件。

## 步骤 3：定义 Dataset

后续的清单和脚本都保存在步骤 2 创建的 `vllm-lmcache` 目录中。Mooncake 没有底层存储，`mountPoint` 只是占位：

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

## 步骤 4：定义 CacheRuntimeClass

定义 Mooncake master 和 worker 的拓扑：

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

**关键字段说明**

- `topology.master`：运行 `mooncake_master`。端口 `50051` 用于 RPC，`8080` 提供 HTTP 元数据服务，`9003` 提供指标。
- `topology.master.executionEntries.reportSummary`：Fluid 通过它查询缓存用量，并更新到 Dataset 状态中。
- `topology.worker`：运行 `mooncake_client`，用自身的进程内存提供存储段。`50052` 是它的 RPC 端口，这里用作就绪探针。KV Cache 由 Mooncake Transfer Engine 通过 RDMA 读写。
- `service.headless`：为 master 和 worker 创建无头服务，LMCache 通过 master Pod 的 DNS 名称连接缓存池。
- `MC_PROTOCOL` 和 `MC_DEVICE_NAMES`：由步骤 1 修改后的启动脚本读取，分别指定传输协议和 RDMA 设备名。设备名按 worker 节点的实际值填写。
- `securityContext`：worker 以 root 特权运行，从而获得 `CAP_IPC_LOCK`，并能通过挂载的 `/dev/infiniband` 访问 `uverbs*` 设备，调用 `ibv_reg_mr` 注册存储段。
- `resources.limits.memory`：worker 的内存上限，需要大于存储段的 `quota`。

## 步骤 5：创建 CacheRuntime

创建与 Dataset 同名的 CacheRuntime，启动 1 个 master 和 2 个 worker：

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

**关键字段说明**

- `runtimeClassName`：引用步骤 4 定义的 CacheRuntimeClass。
- `worker.replicas`：worker 数量，每个 worker 提供一个存储段。
- `worker.tieredStore.levels[0].emptyDir.quota`：单个存储段的大小。本例 2 个 worker 各 4 GiB，共 8 GiB。
- 如果只有部分节点有 RDMA 网卡，可以通过 `spec.worker.nodeSelector` 把 worker 调度到这些节点，vLLM 也要设置相应的 `nodeSelector`。

## 步骤 6：验证资源就绪

部署 vLLM 之前，先确认 master 和 2 个 worker 都处于 `1/1 Running`，Dataset 为 `Bound`，`CACHE CAPACITY` 为 `8.00GiB`：

```shell
# 查看 master 和 worker
$ kubectl get pods -l cacheruntime.fluid.io/name=mooncake-kvcache -o wide
NAME                        READY   STATUS    RESTARTS   AGE   IP            NODE
mooncake-kvcache-master-0   1/1     Running   0          2m    10.244.1.10   node-2
mooncake-kvcache-worker-0   1/1     Running   0          2m    10.244.1.11   node-2
mooncake-kvcache-worker-1   1/1     Running   0          2m    10.244.2.12   node-1

# 查看 Dataset 状态
$ kubectl get dataset mooncake-kvcache
NAME               UFS TOTAL SIZE   CACHED   CACHE CAPACITY   CACHED PERCENTAGE   PHASE   AGE
mooncake-kvcache   8.00GiB          0B       8.00GiB          0.0                 Bound   2m
```

`CACHE CAPACITY` 达到 `8.00GiB`，说明两个存储段都已挂载。再查看 worker 日志，确认 RDMA 设备已经初始化：

```shell
$ for i in 0 1; do kubectl logs mooncake-kvcache-worker-$i | grep 'RDMA device:'; done
... rdma_context.cpp:290] RDMA device: rxe0, LID: 0, GID: (GID_Index 1) ...
... rdma_context.cpp:290] RDMA device: rxe0, LID: 0, GID: (GID_Index 1) ...
```

## 步骤 7：部署 vLLM 实例

A、B 两个实例共用一份模板，部署时替换其中的 `NAME` 和 `VLLM_IMAGE`。heredoc 使用 `'EOF'`，是为了原样保留反斜线和 `$(POD_IP)` 这类引用，由 Kubernetes 在启动容器时展开：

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
            # LMCache 的 L2：Fluid 管理的 Mooncake 缓存池。
            # 引号需要转义，因为这段 JSON 会被嵌入下面的 KV_TRANSFER_CONFIG。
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
            # vLLM 的 /metrics 中包含外部前缀命中计数
            - name: PROMETHEUS_MULTIPROC_DIR
              value: /tmp/prometheus-multiproc
          # 访问 RDMA 设备并把 L1 内存注册到网卡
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

先部署 A，就绪后再部署 B。A 创建失败或没有就绪时，循环直接退出：

```shell
$ for name in vllm-a vllm-b; do
    sed -e "s/NAME/$name/g" -e "s#VLLM_IMAGE#$VLLM_IMAGE#" vllm.yaml | kubectl create -f - &&
    kubectl rollout status deploy/$name --timeout=20m || break
  done
```

**关键字段说明**

- `kv_connector: LMCacheMPConnector`：使用 LMCache 的 MP 模式。
- `kv_role: kv_both`：实例既向缓存池写入，也从中读取。
- `lmcache.mp.autostart: true`：在 vLLM 容器内自动启动 LMCache server。
- `lmcache.mp.autostart.server_args`：LMCache server 的启动参数。
  - `--l1-size-gb 2 --eviction-policy LRU`：L1 使用 2 GiB CPU 内存，按 LRU 淘汰。这两个参数需要一起设置。
  - `--chunk-size 256`：KV Cache 按 256 个 token 分块。
  - `--l2-adapter`：L2 配置，内容取自 `L2_ADAPTER`。
- `L2_ADAPTER`：`type` 指定使用 Mooncake 适配器，地址、协议、设备名和缓冲区等参数传给 Mooncake 的 `setup_internal()`。
  - `local_hostname`：vLLM Pod 的 IP。
  - `metadata_server` 和 `master_server_addr`：master Pod 的地址。命名空间或集群域名不同时，需要相应修改。
  - `global_segment_size: "0"`：vLLM 不向缓存池贡献内存，容量全部由 worker 提供。
  - `protocol: "rdma"` 和 `rdma_devices`：使用 RDMA 传输，设备名按 vLLM 节点的实际值填写。
- `securityContext.privileged` 和 `/dev/infiniband` 挂载：让 vLLM 中的 Mooncake 客户端能访问 RDMA 设备，注册 L1 内存和本地缓冲区。
- `podAntiAffinity`：把 A、B 调度到不同节点。

## 步骤 8：验证 KV Cache 跨实例复用

先确认 B 已经加载了 LMCache 的连接器，Mooncake 客户端已初始化 RDMA 设备，L2 适配器也开启了 L1 内存预注册：

```shell
$ kubectl logs deploy/vllm-b | grep -m1 'Using external LMCacheMPConnector'
... Using external LMCacheMPConnector from lmcache.integration.vllm.lmcache_mp_connector ...
$ kubectl logs deploy/vllm-b | grep -E 'RDMA device:|Created Mooncake Store L2 adapter'
... rdma_context.cpp:290] RDMA device: rxe0, LID: 0, GID: (GID_Index 1) ...
... Created Mooncake Store L2 adapter (workers=4, per_op_workers=None, preregister_l1_memory=True) ...
```

测试脚本先给 A、B 各发一个短请求预热，再依次发出三个请求并记录 TTFT：

1. 向 A 发送一段约 3500 词的长前缀。A 算完后，LMCache 把 KV Cache 写入缓存池。
2. 向 B 发送相同的前缀，B 应能从缓存池读到 KV Cache。
3. 向 B 发送一段等长的新前缀，作为对照。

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

在 A 的容器里运行脚本。最后一个参数是第 1 个请求之后的等待秒数，给 LMCache 的异步写入留出时间：

```shell
$ kubectl exec -i deploy/vllm-a -- python3 - http://vllm-a:8000 http://vllm-b:8000 2 < ttft_test.py
1. shared prefix -> A                  TTFT =    219.1 ms
2. shared prefix -> B (expected hit)   TTFT =    159.8 ms
3. fresh prefix  -> B (control)        TTFT =    216.4 ms
```

单轮 TTFT 波动较大，是否命中以 B 的 LMCache L2 命中数为准。LMCache server 的指标只能在 vLLM Pod 内通过 `127.0.0.1:8080` 访问：

```shell
$ kubectl exec deploy/vllm-b -- python3 -c \
    "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:8080/metrics').read().decode())" \
    | grep -E '^lmcache_mp_lookup_hit_l[12]_tokens'
lmcache_mp_lookup_hit_l1_tokens_total{cache_salt="",model_name="/models/Qwen2.5-1.5B-Instruct"} 0.0
lmcache_mp_lookup_hit_l2_tokens_total{cache_salt="",model_name="/models/Qwen2.5-1.5B-Instruct"} 3328.0
```

B 的 L1 命中为 0，L2 命中 3328 个 token，也就是从 Mooncake 读到了 A 写入的 13 个块（每块 256 个 token）。这些计数是累计值，多次运行时请比较前后的差值。

vLLM 大约每 10 秒打印一次统计信息，稍等片刻再查看 B 的外部前缀命中率：

```shell
$ kubectl logs deploy/vllm-b | grep 'External prefix cache hit rate' | tail -1
... Prefix cache hit rate: 0.0%, External prefix cache hit rate: 47.3%
```

实验在单机 kind 集群上进行：两个 worker 节点共用一张 RTX 4090 Laptop 和同一个 Soft-RoCE 设备 `rxe0`（由 `rdma_rxe` 内核模块用 CPU 模拟 RDMA），模型为 Qwen2.5-1.5B-Instruct。连续测试 100 轮，平均 TTFT 为：A 首次 188.1 ms，B 命中 141.8 ms，B 对照 187.3 ms。B 的外部前缀命中率为 47.3%。

在同一台机器上改用 TCP，B 命中的平均 TTFT 为 84.5 ms，比 Soft-RoCE 快。因此这里的结果只说明 RDMA 链路可用，硬件 RDMA 网卡的性能需要另行测试。

最后查看缓存池用量。Fluid 定期执行 `reportSummary`，写入后大约 1 分钟 Dataset 状态才会更新：

```shell
$ kubectl get dataset mooncake-kvcache
NAME               UFS TOTAL SIZE   CACHED      CACHE CAPACITY   CACHED PERCENTAGE   PHASE
mooncake-kvcache   8.00GiB          182.00MiB   8.00GiB          2.2                 Bound
```

`182.00MiB` 是空缓存池跑完一轮后的用量：两段长前缀各 13 块，每块约 7 MiB。再次运行时用量会继续增加。

## 常见问题

### vLLM 日志中出现 `vLLM lacks on_kv_cache_ready`

vLLM v0.33.0 还没有这个回调，LMCache 0.5.9 会退回旧的 KV Cache 注册方式。步骤 8 已验证跨实例复用正常，可以忽略。

### 无法从集群中采集 LMCache server 的指标

通过 `lmcache.mp.autostart` 启动的 HTTP 服务只监听 `127.0.0.1`，也不支持 `--http-host` 参数，所以集群中的 Prometheus 抓不到它的 `/metrics`。可以按步骤 8 的方法在 vLLM Pod 内查看。

vLLM 自身的 `/metrics`（端口 8000）中有 `vllm:external_prefix_cache_hits_total` 和 `vllm:external_prefix_cache_queries_total`，两者相除即为外部 KV Cache 命中率。

### KV Cache 没有写入缓存池，客户端报 `invalid rpc arg`

通常是缓存池和 vLLM 中的 Mooncake 版本不一致。请核对步骤 1 中 `mooncake-transfer-engine-non-cuda` 的版本是否为 `0.3.13.post1`，步骤 2 中 `MOONCAKE_REF` 是否为 `v0.3.13.post1`。更换 CacheRuntimeClass 的镜像后，需要删除并重建 CacheRuntime 才会生效。

### worker 或 vLLM 日志中没有出现 `RDMA device:`

先确认节点上存在 `/dev/infiniband/uverbs*`，再进入 worker 容器检查设备，端口状态应为 `PORT_ACTIVE`：

```shell
$ kubectl exec mooncake-kvcache-worker-0 -- ibv_devinfo
```

然后按 `rdma link show` 的输出设置 worker 的 `MC_DEVICE_NAMES` 和 vLLM 的 `rdma_devices`。注意 `rdma_devices` 要写在 `L2_ADAPTER` 里，写成 `device_name` 不会生效。

### RoCE 网卡上建连失败

Mooncake 会自动选择 GID 索引，日志中可以看到 `Find best gid index`。如果选错，可以在 worker 和 vLLM 中用环境变量 `MC_GID_INDEX` 指定 GID 索引；多端口网卡还可以用 `MC_IB_PORT` 指定端口。

### 日志中出现 `ibv_reg_mr` 失败

注册内存需要 `CAP_IPC_LOCK` 权限，或者足够大的锁定内存上限（`ulimit -l`）。本例中每个 worker 注册 4 GiB 存储段，每个 vLLM Pod 注册 2 GiB L1 和 1 GiB 本地缓冲区。`privileged: true` 已带有 `CAP_IPC_LOCK`；不使用特权模式时，需要为容器单独添加这项能力，或调高锁定内存上限。容器的内存限制与锁定内存上限是两回事，调大前者没有用。

## 环境清理

依次删除 vLLM、CacheRuntime、CacheRuntimeClass 和 Dataset：

```shell
$ for name in vllm-b vllm-a; do sed -e "s/NAME/$name/g" -e "s#VLLM_IMAGE#$VLLM_IMAGE#" vllm.yaml | kubectl delete -f -; done
$ kubectl delete -f runtime.yaml
$ kubectl delete -f runtimeclass.yaml
$ kubectl delete -f dataset.yaml
```
