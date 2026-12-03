# 晴野农场 · Sunnyfield Farm

一座可以直接玩的田园小游戏：十二块田、六种作物、乡间订单，以及会摇尾巴的柯基“小麦”。

## 开始游戏

双击本目录的 `index.html`，使用 Chrome、Edge 或其他现代浏览器打开即可。图片、字体和脚本均随目录提供，游玩无需安装依赖，也无需连接网络。

也可以在本目录运行 `python -m http.server 4177 --bind 127.0.0.1`，然后在浏览器中打开 `http://127.0.0.1:4177/`。

## 玩法

- 点有绿色勾号的作物收获，也可以使用“一键收获”。
- 在种子口袋选种，再点击空田播种；用完后到集市购买。
- 浇水可将作物的生长期缩短 35%，每块田可浇一次。
- 作物会按照实际经过的时间生长，离开页面后也会继续计时。
- 收成可以在仓库出售，或按订单交付，获得金币与经验。
- 点击农场右上角展开视野；展开后仍可选种和购买种子。放大后可拖动地图。
- 点击小狗可以摸摸它；音效可在顶部关闭。

进度保存在当前浏览器的本机存储中。更换浏览器、访问地址或移动文件可能使用不同的存档；清除浏览器数据也会清除进度。浏览器禁用存储时，游戏仍可进行，页面会显示仅保存当前进度。

## 文件

| 文件 | 内容 |
| --- | --- |
| `index.html` / `farm.css` | 页面、弹窗和手机横竖屏布局 |
| `model.js` | 生长计时、库存、交易、订单和存档 |
| `farm.js` | 玩家操作、提示、音效和收获动画 |
| `meadow.js` | Canvas 动画、投影命中、地图缩放和拖动 |
| `assets/` | 横竖屏场景、作物图集、柯基动画、投影坐标及字体图标 |
| `art/` | Python + Blender 建模与渲染源文件 |

场景、作物和小狗使用 Blender 建模渲染；浏览器用 Canvas 2D 绘制作物生长、风车、水波、蝴蝶及操作特效。

## 重新生成美术资源

游戏已附带生成好的资源。只有修改模型时才需要安装含 `bpy 4.5`、`numpy` 和 `Pillow` 的兼容 Python 环境。

在本目录依次运行：

```powershell
python art/build_scene.py
python art/build_sprites.py
python art/build_dog.py
$env:FARM_PORTRAIT = '1'
python art/build_scene.py
Remove-Item Env:FARM_PORTRAIT
```

`FARM_PREVIEW=1` 可生成快速场景预览。正式渲染会把资源和对应的地块投影写入 `assets/`；中间图像保存在系统临时目录的 `sunnyfield-workshop/`。

字体与图标的许可文件位于 `assets/nunito-OFL.txt` 和 `assets/icons-LICENSE.txt`。
