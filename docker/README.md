# Building Fluid images

Run builds from the repository root with BuildKit enabled. The Makefile selects
the target and supplies the image tag, Helm version and Fluid version.

```sh
make docker-build-dataset-controller
make docker-build-csi
make docker-build-all
```

For direct Docker builds, specify the target explicitly. Controllers require a
non-empty `FLUID_VERSION` for the runtime charts.

```sh
docker build -f docker/Dockerfile --target dataset \
  --build-arg FLUID_VERSION=v1.1.0-dev -t dataset-controller:dev .
docker build -f docker/Dockerfile --target csi -t fluid-csi:dev .
```

| Image group | Targets |
| --- | --- |
| Controllers | `dataset`, `application` |
| Runtime controllers | `alluxioruntime`, `jindoruntime`, `juicefsruntime`, `thinruntime`, `cacheruntime`, `efcruntime`, `vineyardruntime` |
| Other components | `csi`, `webhook`, `crds` |

To add a controller, define its own builder from `controller-source` and a final stage
from `controller-with-charts`. Use `controller-base` when the image needs only
selected charts, as in `jindoruntime`. Reference the final stage in both the
local and multi-platform build rules in the Makefile.

## File prefetcher

The file prefetcher uses a standalone Debian and Python image. Build it
separately from the repository root with either command.

```sh
make docker-build-prefetcher
docker build -f docker/Dockerfile.fileprefetch -t fluid-file-prefetcher:dev .
```
