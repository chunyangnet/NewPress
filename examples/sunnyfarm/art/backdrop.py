"""Paint the distant sky with low-contrast layers behind the studio models."""
import math
import random
from PIL import Image, ImageDraw, ImageFilter, ImageEnhance

def composite(foreground):
    w,h=foreground.size
    sky=Image.new('RGBA',(w,h));draw=ImageDraw.Draw(sky)
    for y in range(h):
        t=min(1,y/(h*.28));draw.line((0,y,w,y), fill=(int(139+t*69),int(209+t*24),int(225-t*14),255))
    for cx,cy,size in [(.16,.029,.041),(.40,.026,.047),(.72,.02,.051),(.95,.05,.042)]:
        for dx,dy,s in [(-.55,.11,.49),(-.20,-.12,.68),(.16,-.10,.70),(.63,.20,.40)]:
            x=cx*w+dx*size*w;y=cy*h+dy*size*h;rr=s*size*w;draw.ellipse((x-rr,y-rr*.44,x+rr,y+rr*.40),fill=(244,245,216,235))
    def height(x,f,a,off):
        return off+math.sin(f*x+.7)*a+math.sin(x*f*1.68-.93)*a*.46+math.cos(x*f*3.13)*a*.19
    def ridge(f,a,off,base,tone):
        coords=[(x,height(x/w,f,a*h,off*h)) for x in range(-2,w+5,4)];draw.polygon(coords+[(w,h),(0,h)],fill=tone)
        return coords
    ridge(10,.023,.071,None,'#94c5bd');ridge(12,.019,.104,None,'#91bea1');ridge(13,.017,.130,None,'#a2c58f')
    rnd=random.Random(427);layer=Image.new('RGBA',(w,h));d=ImageDraw.Draw(layer)
    for i in range(260):
        x=rnd.randrange(w);y=height(x/w,13,.017*h,.14*h);size=rnd.uniform(2.0,6.5)*w/1920
        d.polygon([(x-size*.72,y),(x,y-size*2.7),(x+size*.72,y)],fill=rnd.choice(['#8eb499','#9dbb93','#94b78d']))
    sky=Image.alpha_composite(sky,layer.filter(ImageFilter.GaussianBlur(.6)));sky.alpha_composite(foreground.convert('RGBA'))
    im=ImageEnhance.Color(sky.convert('RGB')).enhance(1.12)
    return ImageEnhance.Brightness(im).enhance(1.026)
