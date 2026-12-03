# NVKE composite release inputs

The [release composite](nvke-release.composite.yaml) is the maintained production/nightly entry point.
It pins five NVKE family files and the [GB200 AICR member](../accelerated-clusters/nvke-gb200.yaml), selecting 67 payload
outputs and the composite-owned `aicr-inventory` as the 68th required output.
Development keeps the [payload-only composite](nvke.composite.yaml) and its 67 outputs.
