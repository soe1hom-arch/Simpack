### Extract all partitions from slot 0 (default)
simpack super.img
simpack -v -o parts/ super.img

### Select LP slot (0, 1, or all)
simpack -l --slot 1 super.img
simpack --slot all -v -o parts/ super.img

### List or extract specific partitions
simpack -l -p system_a,vendor_a super.img
simpack -p system_a -p product_a -o out/ super.img

### Dump LP metadata as JSON
simpack --dump super.img > lp.json

### Multi-device super image
simpack super.img super.1.img
simpack --device super.1.img -o parts/ super.img

### Sparse to raw (simg2img equivalent)
simpack --to-raw system.img system.raw.img
simpack --to-raw --verify-crc -o - system.img > system.raw.img
cat system.img | simpack --to-raw -o - - > system.raw.img

### Raw to sparse (img2simg equivalent)
simpack --to-sparse --block-size 4096 system.raw.img system.sparse.img
simpack --to-sparse -o - system.raw.img > system.sparse.img

### Pack directory of .img files into super.img (lpmake equivalent)
simpack --pack -v -o super_new.img super.parts/
simpack --pack --pack-sparse --device-size 9126805504 --slots 2 --group main -o super_sparse.img super.parts/

### Version and help
simpack --version
simpack -h
