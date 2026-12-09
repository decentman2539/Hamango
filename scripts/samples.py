"""Generate the three local reader fixtures from the repository root."""
from io import BytesIO
from pathlib import Path
from zipfile import ZipFile, ZipInfo

from PIL import Image, ImageDraw, ImageFont

title_font = ImageFont.truetype("DejaVuSans.ttf", 44)
page_font = ImageFont.truetype("DejaVuSans.ttf", 28)

library = Path(".local/library")
library.mkdir(parents=True, exist_ok=True)
for title, count, color in [
    ("Moon Atlas", 10, "#314866"),
    ("Fern Valley", 4, "#36594d"),
    ("Amber Coast", 6, "#975837"),
]:
    target = library / f"{title}.cbz"
    with ZipFile(target.with_suffix(".tmp"), "w") as book:
        for number in range(1, count + 1):
            page = Image.new("RGB", (480, 680), color)
            draw = ImageDraw.Draw(page)
            draw.ellipse((238, 75, 370, 207), fill="#f4dec2")
            for ridge in range(4):
                y = 285 + 36 * ridge
                draw.line([(0, y), (138, y-80), (260, y-22-number),
                           (390, y-100), (480, y-60)], fill="#dccaaa", width=3)
            draw.text((32, 465), title, font=title_font)
            draw.text((34, 560), f"Page {number} / {count}", font=page_font)
            buffer = BytesIO()
            page.save(buffer, "PNG")
            book.writestr(ZipInfo(f"{number}.png"), buffer.getvalue())
    target.with_suffix(".tmp").replace(target)
