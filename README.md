
# 地图下载器 Tiler - map tiles downloader

A well-polished tile downloader

一个极速地图下载框架，支持谷歌、百度、高德、天地图、Mapbox、OSM、四维、易图通等。

## NLSC 3D MODELSET

项目同时提供 NLSC MODELSET 原始节点的可续传下载、带纹理 GLB 转换、3D Tiles
1.1 层级构建和 CesiumJS 本地预览。完整的环境准备、命令参数、输出目录、断点恢复
和双子树部署说明见 [NLSC MODELSET 下载与 3D Tiles 构建](nlscdownload/README.md)。

## 瓦片控制台（console）

`console/` 是部署在 k8s 里的 Web 控制台：浏览 MinIO 上的 pmtiles、查看各图层已配置的
`[[lrs]]` 区域、在地图上圈选新区域并派发下载 Job（可逐次指定代理），以及实时查看 Job 日志。
下载与打包默认拆成两步：下载完成后图层标记「待打包」，确认下载结果后再点「打包上传」，
把整个目录打成 pmtiles 覆盖 MinIO 上的同名文件；派发时勾选「下载完成后自动打包」则一步完成。

本地调试：`kubectl proxy --port=18001` 后以
`KUBE_API=http://127.0.0.1:18001 DRY_RUN=1 LAYERS_FILE=<layers.json> MINIO_*=... go run .`
启动，`DRY_RUN=1` 时所有写请求只做服务端校验，不会改动集群。

- 支持多任务多线程配置，可任意设置

- 支持不同层级设置不同下载范围，以加速下载

- 支持轮廓精准下载，支持轮廓裁剪

- 支持矢量瓦片数据下载

- 支持文件和MBTILES两种存储方式

- 支持自定义瓦片地址

## 使用方式

1. 下载源代码在对应的平台上自己编译

2. 直接release发布页面, 下载对应平台的预编译程序

参照配置文件中的示例url更改为想要下载的地图地址，即可启动下载任务~
> 例如: url = "http://mt0.google.com/vt/lyrs=s&x={x}&y={y}&z={z}" ,地址中瓦片的xyz使用{x}{y}{z}代替，其他保持不变。

### Esri Wayback 影像

[示例配置](examples/esri-wayback-3692/)固定使用 2026-11-18 发布的 Wayback 版本 `3692`，初始范围覆盖一张 z6 瓦片。
首次接入控制台时，在控制台使用的命名空间创建目录中定义的两个 ConfigMap，再将 `layer.json` 的对象加入控制台 `layers.json` 的 `layers` 数组。
有图层配置后，可以在控制台圈选新区域和下载层级。Esri 的离线使用授权以[图层条款](https://www.arcgis.com/home/item.html?id=83b1b21c156f4c62a6dc0d90b088879c)为准。

## 谷歌地图说明
- 影像层
  谷歌影像，分有偏移和无偏移两种，下载国内有偏移的影像需要在连接中加地区字段，如下为大陆地区偏移影像
  > url = "http://mt0.google.com/vt/lyrs=s&gl=CN&x={x}&y={y}&z={z}"
- 标注层
  影像标注，中文标注只有火星坐标，谷歌并不提供无偏移标注图层，所以通常只能下载有偏移的标注层，如下为大陆地区偏移标注
  > url = "http://mt0.google.com/vt/lyrs=h&gl=CN&x={x}&y={y}&z={z}"
- 使用
  在实际的使用中，要么保持系统的无偏移（这个时候需要校准有偏移的标注层），要么保持影像和标注的都有偏移，使用火星算法处理自己的数据

#### 谷歌图层类型lyrs=
- h 街道图，透明街道+标注
- m 街道图
- p 街道图
- r 街道图
- s 影像无标注
- t 地形图
- y 影像含标注


## 天地图说明
- 天地图影像,img_w
  > url = "https://t0.tianditu.gov.cn/DataServer?T=img_w&x={x}&y={y}&l={z}&tk=75f0434f240669f4a2df6359275146d2"
- 影像标注层,cia_w
  > url = "https://t0.tianditu.gov.cn/DataServer?T=cia_w&x={x}&y={y}&l={z}&tk=75f0434f240669f4a2df6359275146d2"

- 天地图矢量(地形图),vec_w
  > url = "https://t0.tianditu.gov.cn/DataServer?T=vec_w&x={x}&y={y}&l={z}&tk=75f0434f240669f4a2df6359275146d2"
- 矢量标注层,cva_w
  > url = "https://t0.tianditu.gov.cn/DataServer?T=cva_w&x={x}&y={y}&l={z}&tk=75f0434f240669f4a2df6359275146d2"

> 工具已经处理了天地图429限制，请合理使用！！！
