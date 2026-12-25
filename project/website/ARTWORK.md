# 官网故事画面

本轮使用内置 imagegen 生成概念图，非软件截图。源图压缩为 WebP 后放在 `src/`。

## storyboards.webp

Create a widescreen cinematic 16:9 editorial concept artwork for an AI short drama website, no text, no letters, no logos, no interface. A cinematic production design storyboard spread, visually sophisticated high-end Japanese ink graphic novel meets realistic film still, monochrome charcoal and muted lavender highlights. A young East Asian woman with a dark bob and charcoal coat stands under an illuminated street lamp in a rain-soaked city alley at night, a distant man in an overcoat is silhouetted near a neon doorway. Three cinematic perspectives integrated in a single seamless composition from a closeup of a handwritten sketch on paper in foreground left, through midground rough charcoal storyboard outlines, into a fully rendered dramatic widescreen film frame on right. Strong depth, rain, atmospheric backlighting, luxurious film grain, detailed hand ink texture, no typography. The rendered scene should dominate the right two thirds. Landscape wide composition.

## editing-room.webp

Wide 16:9 cinematic editorial illustration for a premium AI filmmaking studio website. No text, no typography, no logos, no legible UI. An evocative three-quarter view of an elegant dark digital film editing desk in a dim studio, large ultrawide monitor showing a beautiful cinematic scene of a short-haired East Asian woman in a dark coat under a street lamp in a rainy city alley at night, with an enigmatic man in the distance. Below the image on the monitor an abstract realistic multitrack editing timeline with violet and blue clip blocks and audio waveforms, no readable text. The desk has a subtle physical control surface and headphones, violet practical light, rich charcoal blacks, precise photographic detail and subtle grain, cinematic atmosphere. Composition with main monitor centered and space around it, restrained elegant lavender and blue accents. Sophisticated photorealistic concept art, wide landscape.

## 古装创作过程与风格展映

本轮使用内置 imagegen。画风方向参考 Wails 美术分类中的真人电影、三维动画与科幻场景。概念图由 imagegen 生成，未调用 Wails 的实际模型或付费接口。

### palace-film.webp

A breathtaking high-budget Chinese historical fantasy drama film still, widescreen 16:9 cinematic composition. A young noblewoman in flowing ivory and muted crimson hanfu with elegant hair ornaments stands on the right side of a vast ancient Chinese palace courtyard in fine rain, turning her head as wind lifts her long sleeves and hair. In the middle distance a distant figure under a traditional covered corridor, glowing amber lanterns, layered dark tiled roofs, mist and wet stone reflecting warm light. Majestic architectural depth, exquisite fabric and natural skin, atmospheric volumetric lighting, restrained deep teal shadows and luminous warm gold, sophisticated cinematic color grading, photorealistic prestige film cinematography, finely detailed 35mm film grain. Wide shot with room on left for website text. No typography, no watermark, no logos, no modern objects, no weapons.

### palace-sketch.webp

Transform the supplied historical Chinese palace courtyard film still into a professional monochrome graphite storyboard drawing on dark charcoal paper. Preserve the exact wide composition, perspective, woman on right in flowing hanfu, buildings, distant figure and lantern positions. Fine silver pencil linework with crosshatching and loose cinematic construction lines, elegant dramatic chiaroscuro, no text, no borders, no labels, no color. It should align precisely with the supplied image for a scroll-driven drawing-to-film reveal.

### style-forest.webp

Wide 16:9 premium animated fantasy feature film concept frame, original stylized 3D animation art. A small red fox with richly detailed fluffy fur and large expressive eyes stands on mossy rocks in an enchanted forest of enormous ferns, soft shafts of golden dawn light and drifting fireflies. Charming natural animal anatomy, lush tactile environment, sophisticated cinematic depth of field, warm amber and emerald color palette, beautiful high-end production design. Strong clear subject positioned center-right, expansive environment. No text, no logo, no watermark.

### style-city.webp

Wide 16:9 cinematic science fiction environment concept art for a premium original film. An immense futuristic coastal city at blue hour, elegant layered architecture and elevated transit lines curving through a canyon of towers, mist rolling off the sea, subtle warm windows and luminous cyan details, spectacular scale, richly detailed architectural design, atmospheric realistic photographic lighting, high-end production design, sophisticated restrained teal and indigo color grading. Wide establishing shot, no people close up, no text, no logos, no watermark.

### style-ink.webp

Wide 16:9 original Chinese ink-wash animation film concept frame. A lone traveler in flowing traditional robes walks along a narrow winding path between towering misty mountain peaks and a tranquil river. Expressive black ink brushwork, delicate rice paper texture, sophisticated negative space and layered gray ink washes, a restrained vermilion accent on the traveler's umbrella, elegant atmospheric depth, classic Chinese landscape painting composition with cinematic framing, refined high-end hand-painted animation production art. No text, no calligraphy, no logos, no watermark.

### 宫苑视差图层

`palace-background.webp` 和 `palace-person.webp` 从 `palace-film.webp` 派生。
使用 [图层处理脚本](tools/make_palace_layers.py) 以轮廓和 GrabCut 分离前景，并对背景空缺进行图像修补。
脚本需要 Python、OpenCV、NumPy 和 Pillow，运行时网站只读取 WebP 文件。
前景使用透明通道，网页以小幅位移模拟景深，雨和灯光由独立 CSS 图层驱动。

## 现代雨夜创作演示

内置 imagegen 生成 `src/street-film.webp`，再以成片为参考生成
`src/street-sketch.webp`。源图为 1672 × 941，压缩为 WebP。
成片提示词以现代霓虹雨夜街道、深色风衣女子回望、湿路反光、
电影级光影和宽幅构图为主。分镜提示词要求保留原图构图、人物位置和建筑轮廓，
转换为深色炭纸上的银灰石墨线稿与交叉排线，无文字和标志。

### 生成提示词

成片使用内置 imagegen

> Create a premium photorealistic cinematic widescreen 16:9 film still for an AI filmmaking website. Contemporary neon-lit rainy city street at night, a stylish young East Asian woman in a dark modern trench coat, short black hair, positioned on the right third turning her head toward the street, wet pavement with vivid magenta and cyan reflections, distant passing traffic bokeh, layered modern storefront architecture and atmospheric rain. Wide establishing medium shot, strong cinematic depth, richly textured realistic lighting, refined restrained color grading, high-end feature film cinematography. Left half mostly dark atmospheric street with room for overlay text. No text, no readable signage, no logos, no watermark. Landscape 16:9 composition.

分镜使用内置 imagegen，以成片为参考

> Transform this exact film still into a refined monochrome graphite pencil storyboard drawing on dark charcoal paper. Preserve the exact wide 16:9 composition, framing, subject position, woman's face and coat silhouette, building edges and street perspective. Fine silver graphite outlines, crosshatching, expressive construction strokes, strong readable chiaroscuro. No color, text, borders, labels or logos. This will align with the original for a scroll-driven reveal, so keep all major contours in their original positions.
