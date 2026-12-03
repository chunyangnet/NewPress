"""Build the miniature in Blender and export an orthographic plate and hit map.

Run with a Python environment containing bpy 4.5, numpy and Pillow.
Set FARM_PORTRAIT=1 for the tall camera. FARM_PREVIEW=1 renders a composition proof.
"""
import os
from studio import (ASSETS, TEMP, PREVIEW, bpy, scene, Vector, math, json, Image, pi,
                    sin, cos, rng, hd, RX, RY, mottled, box, ball, rod, line, mesh_obj, proj)

# Both cameras use the same image density, so the crops cast at the same scale.
portrait = os.getenv('FARM_PORTRAIT') == '1'
if portrait:
    scene.render.resolution_x, scene.render.resolution_y = 1200, 1920
cottage_site = (3.25, -5.55) if portrait else (5.75, -3.55)
market_site = (5.04, -.30) if portrait else (7.05, 1.05)
pond_site = (-4.40, -3.55) if portrait else (-7.0, .30)
windmill_site = (-2.35, -7.35) if portrait else (-3.1, -4.98)
far_edge = -10.45 if portrait else -7.43

grass=mottled('Soft clover lawn','679E41','B2C952',.56,2,.014)
soil=mottled('Cocoa field','764626','A86B38',3,2,.016)
sand=mottled('Sun-warmed path','D0AF7B','ECD09C',2.0,2,.012)
# A gently rolling skyline is composited behind the straight-on projected landscape.
verts=[]
for i in range(73):
    h=-24+i*48/72;edge=far_edge+.22*sin(h*.31)-.17*cos(h*.68)
    verts.extend([hd(h,edge,-.015),hd(h,18,-.015)])
mesh_obj('Orchard meadow',verts,[(i*2,i*2+2,i*2+3,i*2+1) for i in range(72)],grass)

# Paths are continuous ribbons with uneven hand-cut edges.
def path_h(points,width,mat=sand):
    points=[Vector(hd(h,d,.006)) for h,d in points];pts=[];faces=[]
    for i,p in enumerate(points):
        v=(points[min(i+1,len(points)-1)]-points[max(0,i-1)]).normalized();n=Vector((-v.y,v.x,0))
        pts.extend((tuple(p+n*width*.5),tuple(p-n*width*.5)))
        if i:faces.append((i*2-2,i*2-1,i*2+1,i*2))
    mesh_obj('Sandy lane',pts,faces,mat)

def smooth_path(points):
    v=[Vector(p) for p in points];result=[]
    for i in range(len(v)-1):
        a,b,c,d=v[max(i-1,0)],v[i],v[i+1],v[min(i+2,len(v)-1)]
        for j in range(12):
            t=j/12; p=(2*b+(-a+c)*t+(2*a-5*b+4*c-d)*t*t+(-a+3*b-3*c+d)*t**3)*.5;result.append(tuple(p))
    return result+[tuple(v[-1])]
path_h(smooth_path([(-12,-5),(-7,-4.5),(-3,-5.4),(2,-5),(5,-3.6),(5.3,-1),(6.7,1.5),(6.7,4),(8,6),(12,7)]),1.03)
path_h(smooth_path([(-8,10),(-6,7),(-4.7,4.7),(-5.2,1.3),(-4.7,-1.5),(-3.8,-4.8)]),.76)
path_h(smooth_path([(4.4,-3.65),(5.9,-4.3),(7.1,-5.1)]),1.28)
for i in range(170):
    h=rng.uniform(-11,11);d=rng.uniform(-8,8)
    if abs(d+4.7-.5*sin(h))<.34 or (6.3<h<6.8 and 1<d<5):
        ball(hd(h,d,.026),(.055,.027,.010),rng.choice(['C9A56F','EAD6A6','B79E73']),ico=True)

# Roof tiles individually follow both slopes, ending in a row of rounded ridge caps.
wood='A56E43';darkwood='795338'; cream='FFE6AD';trim='E9C287';pane='4A969D'
def roof(cx,cy,base,w,depth,rise,palette):
    pitch=math.atan2(rise,w*.5);length=math.hypot(w*.5,rise)
    for side in [-1,1]:
        box((cx+side*w*.25,cy,base+rise*.5),(length+.06,depth,.15),darkwood,.055,(0,side*pitch,0))
        rows=5;cols=max(5,round(depth/.39));cw=depth/cols
        for r in range(rows):
            v=(r+.52)/rows;x=cx+side*(w*.5)*(1-v);z=base+rise*v
            for j in range(cols):
                y=cy-depth*.5+cw*(j+.5)
                box((x,y,z+.085+r*.006),(length/rows+.13,cw-.009,.105),palette[(j+2*r+rng.randrange(3))%len(palette)],.054,(0,side*pitch,0))
        for far in [-1,1]:
            rod((cx+side*w*.52,cy+far*(depth*.5+.025),base-.04),(cx,cy+far*(depth*.5+.025),base+rise+.10),.082,trim,n=10)
    for j in range(max(5,round(depth/.38))):
        step=depth/max(5,round(depth/.38));rod((cx,cy-depth/2+j*step,base+rise+.12),(cx,cy-depth/2+(j+1)*step-.011,base+rise+.12),.118,palette[1],n=12)

def gable(cx,cy,z,width,depth,rise,mat):
    verts=[(cx-width/2,cy-depth/2,z),(cx+width/2,cy-depth/2,z),(cx,cy-depth/2,z+rise),(cx-width/2,cy+depth/2,z),(cx+width/2,cy+depth/2,z),(cx,cy+depth/2,z+rise)]
    mesh_obj('Gable plaster',verts,[(0,1,2),(3,5,4),(0,3,4,1),(1,4,5,2),(2,5,3,0)],mat)

def window_front(x,y,z,w=.56,h=.62):
    box((x,y,z),(w+.15,.11,h+.13),trim,.06);box((x,y-.06,z),(w,.065,h),pane,.035)
    box((x,y-.105,z),(.042,.06,h+.01),cream,.014);box((x,y-.109,z),(w,.06,.048),cream,.013)
    box((x,y-.12,z-h/2-.035),(w+.22,.23,.085),wood,.025)
    for side in [-1,1]:
        box((x+side*(w/2+.13),y-.015,z),(.17,.10,h),'7BAB9A',.028)
        for i in range(3):box((x+side*(w/2+.13),y-.07,z+(i-1)*.14),(.14,.023,.03),'538B7C',.008)

def planter(x,y,z,w):
    box((x,y,z),(w,.22,.18),'C48553',.035)
    for i in range(9):
        px=x+(i/9-.45)*w;ball((px,y,z+.11),(.105,.09,.11),'608951',ico=True)
        ball((px+rng.uniform(-.045,.04),y-.025,z+.18+rng.uniform(0,.04)),(.055,.06,.055),rng.choice(['FFE8B0','EF9B75','F4D26E']))

def cottage(h,d):
    cx,cy,_=hd(h,d);w,dep,z=2.57,2.15,1.68
    box((cx,cy,.13),(w+.31,dep+.32,.25),'B69A74',.12);box((cx,cy,z/2+.15),(w,dep,z),'F7DBA1',.10)
    gable(cx,cy,z+.14,w,dep,1.03,cream)
    roof(cx,cy,z+.18,w+.53,dep+.55,1.18,['C3603F','DF8052','CE6C45','DA7751','B9563C','E48655'])
    y=cy-dep/2-.05
    for side in (-1,1):box((cx+side*(w/2-.03),y+.04,.98),(.14,.14,1.55),wood,.03)
    doorx=cx-.17;box((doorx,y-.035,.74),(.79,.16,1.33),darkwood,.17);box((doorx,y-.14,.72),(.61,.13,1.20),'80AA91',.095)
    for i in [-1,0,1]:box((doorx+i*.14,y-.212,.74),(.018,.015,1.03),'6B937F',.006)
    ball((doorx+.19,y-.222,.76),(.045,.04,.045),'DDB451');window_front(cx+.80,y,.99,.48,.55);planter(cx+.80,y-.16,.58,.69)
    for i in range(2):box((doorx,y-.25-i*.24,.12-i*.045),(.98+.12*i,.48,.18-i*.06),'BC986C',.055)
    rod((cx, y-.008,2.22),(cx,y-.15,2.22),.25,wood,n=36);rod((cx,y-.15,2.22),(cx,y-.185,2.22),.19,pane,n=36)
    box((cx,y-.191,2.22),(.036,.04,.34),cream,.01);box((cx,y-.194,2.22),(.34,.04,.036),cream,.01)
    for dy in [-.42,.48]:
        box((cx+w/2+.025,cy+dy,1.10),(.13,.65,.76),trim,.045);box((cx+w/2+.098,cy+dy,1.10),(.065,.52,.62),pane,.032)
        box((cx+w/2+.13,cy+dy,1.10),(.04,.04,.63),cream,.009);box((cx+w/2+.14,cy+dy,1.10),(.04,.53,.04),cream,.009)
    chim=(cx+.60,cy+.48);box((*chim,2.87),(.41,.43,.92),'D29E77',.055);box((*chim,3.33),(.53,.54,.15),'A96749',.05);box((*chim,3.41),(.27,.29,.028),'765341',.02)
    for dz in [2.78,3.01,3.20]:box((chim[0]+.10,chim[1]-.225,dz),(.15,.025,.06),'B98163',.01)
    # Climbing vine and its two offshoots on the rendered side wall.
    for i in range(15):
        dz=.27+i*.102;yy=cy+.80+.053*sin(i*.54);surf=cx+w*.5+.082
        if i:rod((surf,last_y,dz-.102),(surf,yy,dz),.016,'778247')
        last_y=yy
        for side in [-1,1]:
            ball((surf+.014,yy+side*.057,dz+.009),(.032,.082,.05),'7A9D54' if i%3 else '9CAF64',rot=(side*.53,0,.05))
    # Lantern with copper cap over the mint-green door.
    bx=cx-.77;by=y-.10;box((bx,by,1.49),(.07,.17,.10),darkwood,.022)
    line([(bx,by-.04,1.53),(bx,by-.16,1.57),(bx,by-.23,1.51)],.024,darkwood)
    ball((bx,by-.22,1.37),(.087,.084,.115),'F5C96B');rod((bx,by-.22,1.45),(bx,by-.22,1.50),.11,'687968',.055,n=8);rod((bx,by-.22,1.24),(bx,by-.22,1.285),.064,'6B796A',.10,n=8)
    # Stacked firewood under the eaves.
    for i in range(5):
        z=.19+(i//3)*.23;yy=cy-.69+(i%3)*.23;rod((cx+1.23,yy,z),(cx+1.65,yy,z),.122,'916343');rod((cx+1.65,yy,z),(cx+1.66,yy,z),.095,'D8AE79')
    return (*chim,3.45)
smoke=cottage(*cottage_site)

# Fruit trees and rounded, individually clustered canopies.
greens=[['498958','6DA15C','86B85E','A1C969'],['547D42','739849','93AF4D','AAC865'],['3C8266','589772','75AE80','91BB77']]
def tree(h,d,scale=1,fruit=False,palette=0):
    x,y,_=hd(h,d);s=scale;colors=greens[palette%len(greens)];z=1.50*s
    rod((x,y,.0),(x+.10*s,y,z),.17*s,'92633C',.105*s)
    for ang in [1.1,3.25,5.2]:
        a=ang+rng.uniform(-.2,.2);tip=(x+cos(a)*.59*s,y+sin(a)*.58*s,1.65*s);rod((x+.05*s,y,.69*s),tip,.10*s,'A37149',.055*s)
    for i in range(10):
        a=i*2.4;rad=.62*s*(.5+rng.random()*.5) if i<8 else .13*s
        loc=(x+cos(a)*rad,y+sin(a)*rad,z+(.16+.46*(i/10))*s)
        rr=(.57+rng.random()*.18)*s;ball(loc,(rr,rr*(.85+rng.random()*.2),rr*(.94+rng.random()*.24)),colors[min(3,i//3)],rot=(rng.random(),rng.random(),rng.random()),sub=2,ico=True)
    for i in range(37):
        a=i*2.4; tilt=rng.uniform(-.54,.97);radius=(1.10+.07*sin(a*5))*s
        xx=x+cos(a)*cos(tilt)*radius; yy=y+sin(a)*cos(tilt)*radius; zz=(1.83+sin(tilt)*.85)*s
        ball((xx,yy,zz),(.148*s,.070*s,.036*s),colors[(i%2)+1],rot=(.2,-tilt,a+.55),sub=1)
    if fruit:
        for i in range(23):
            a=i*2.40;rr=(1.12+rng.uniform(-.09,.09))*s;z=(1.53+rng.random()*.68)*s
            loc=(x+cos(a)*rr,y+sin(a)*rr,z);r=.138*s;ball(loc,(r,r,.93*r),rng.choice(['F6A545','EE9740','FFC45A']),sub=1)
            ball((loc[0]+.035*s,loc[1],z+r*.89),(.061*s,.024*s,.019*s),'588343',rot=(0,-.45,a))

def shrub(h,d,s=.5,c='7AA856'):
    x,y,_=hd(h,d)
    for i in range(4):
        a=i*2.3;ball((x+s*.37*cos(a),y+s*.37*sin(a),s*(.38+.08*(i%2))),(s*.62,s*.57,s*(.55+.08*(i%3))),c,ico=True)

for spec in [(-9.6,-4.5,1.30,True,1),(-8.7,-7,1.1,False,2),(-6.5,-6.3,1.05,True,1),(-4.8,-7.0,.69,False,0),(-1.2,-7.03,.30,False,2),(2.6,-7.05,.47,False,0),(4.1,-7.10,.62,False,2),(8.1,-7.1,1.55,False,0),(9.7,-4.2,1.1,True,1),(10.3,-1,1.4,False,2),(-10.4,1.2,1.13,False,0),(-9.7,6.0,1.3,True,0),(-7.1,7.4,.88,False,0),(9.3,6.4,1.35,True,1),(10.4,3.5,.90,False,0)]:tree(*spec)
if portrait:
    for spec in [(-6.35,-6.4,1.03,True,1), (-5.8,-9.85,.60,False,2),
                 (4.8,-9.20,.81,False,0), (6.4,-5.15,1.04,True,1),
                 (-6.25,3.65,1.05,True,0), (6.30,5.55,.96,False,0),
                 (-5.50,13.7,1.43,True,1), (5.90,14.9,1.53,True,0)]:
        tree(*spec)
for i in range(33):
    h=rng.uniform(-12,12);d=rng.uniform(far_edge+.03,far_edge+.43);shrub(h,d,rng.uniform(.25,.70),rng.choice(['528962','72A16B','77AB64']))
for h,d,s in [(-8.6,-3,.9),(-7.1,-4.1,.44),(-5.7,-5.1,.45),(8.1,-3.8,.65),(8.7,-2.7,.73),(7.9,-6,.55),(9,2.1,.65),(-9,4.7,.65),(-6.9,6.2,.65),(-6,6.7,.53),(4.3,-6.2,.62)]:shrub(h,d,s)

# Slatted fencing, turned posts, and pointed caps.
def fence(h1,d1,h2,d2,num):
    a,b=Vector(hd(h1,d1)),Vector(hd(h2,d2));v=b-a;ang=math.atan2(v.y,v.x);step=v/num
    for i in range(num+1):
        c=a+step*i;box((c.x,c.y,.285),(.19,.19,.57),'CC9A65',.033,rot=(0,0,ang));rod((c.x,c.y,.55),(c.x,c.y,.69),.136,'E7B77C',.015,n=4)
        if i<num:
            mid=c+step*.5
            for z in (.19,.43):box((mid.x,mid.y,z),(step.length,.090,.10),'D5A770',.023,(0,0,ang))
for f in [(-10,-3.75,-6.9,-4.58,4),(-4.15,-5.4,-.25,-5.55,5),(1.60,-5.30,3.9,-5.01,3),(7.65,-4.8,9.3,-4.3,2),(-8,4.75,-6.2,5.8,3),(-6.2,5.8,-4.35,6.2,3),(5.1,5.6,7.0,5.1,3)]:fence(*f)

# Pond shore is ring-meshed so turf, sand and water have separate profiles.
px,py,_=hd(*pond_site);N=88
outline=[]
for i in range(N):
    a=i*2*pi/N;r=1+.095*sin(3*a+.9)+.055*sin(5*a);outline.append(Vector(hd(2.28*cos(a)*r,1.7*sin(a)*r)))
def pond_ring(r1,r2,z1,z2,mat):
    verts=[(px+v.x*r,py+v.y*r,z) for r,z in [(r1,z1),(r2,z2)] for v in outline];faces=[(i,(i+1)%N,(i+1)%N+N,i+N) for i in range(N)];mesh_obj('Pond bank',verts,faces,mat,True)
pond_ring(1.00,1.06,.068,-.015,'B5C272');pond_ring(.91,1.00,.053,.067,'D4BD83');pond_ring(.83,.91,.052,.053,'8EBBA4');pond_ring(.03,.83,.050,.052,'62B9BD');ball((px,py,.048),(.2,.2,.008),'62B9BD')
for i in range(22):
    a=rng.random()*2*pi;v=outline[round(a/(2*pi)*(N-1))];r=rng.uniform(.93,1.02);size=rng.uniform(.08,.23);ball((px+v.x*r,py+v.y*r,.05),(size,size*.69,size*.47),rng.choice(['AAC0A2','A2AC93','D9D3AB','B5B9A4']),rot=(.1,rng.random()*.23,a),ico=True)
for i in range(17):
    a=rng.random()*2*pi;r=rng.uniform(.22,.77);sx=px+1.65*cos(a)*r;sy=py+1.02*sin(a)*r
    if i<10:
        rr=rng.uniform(.10,.22);rod((sx,sy,.054),(sx,sy,.071),rr,rng.choice(['86B965','88BF75','A0C374']),n=18)
        if i%3==0:
            for j in range(5):ball((sx+.045*cos(j*1.256),sy+.045*sin(j*1.256),.096),(.043,.036,.050),'F6B9C7',rot=(0,.45,j*1.256))
    else:
        origin=Vector((sx,sy,.060));line([tuple(origin+Vector(hd(.28*cos(t*.17),.09*sin(t*.17),0))) for t in range(13)],.009,'B3DDCA')
for a in [.25,.55,2.7,3.72]:
    v=outline[int(a/(2*pi)*N)];x,y=px+v.x*.94,py+v.y*.94
    for j in range(7):
        sx=x+rng.uniform(-.17,.17);sy=y+rng.uniform(-.13,.13);hei=rng.uniform(.18,.52);rod((sx,sy,.04),(sx+.035,sy+.01,hei),.013,'779447',.009,n=7)
        if j%2==0:rod((sx+.035,sy+.01,hei-.07),(sx+.04,sy+.01,hei+.07),.031,'986A40',n=9)

# The little dock sits partly over the bank, with sun-bleached boards and mooring pegs.
a=math.atan2(RY,RX)-.20;dc=Vector(hd(pond_site[0]-.5,pond_site[1]+1.39));along=Vector((cos(a),sin(a),0));across=Vector((-sin(a),cos(a),0))
for k in range(8):
    v=dc+along*((k-3.5)*.185);box((v.x,v.y,.24),(.174,.64+(.04 if k%3 else 0),.095),['BE9364','CB9F6F','D6AA79'][k%3],.026,(0,0,a))
    for side in [-1,1]:
        nail=v+across*side*.23;rod((nail.x,nail.y,.288),(nail.x,nail.y,.295),.014,'857255',n=7)
for offset in [-.64,.64]:
    for side in [-1,1]:
        v=dc+along*offset+across*(.36*side);rod((v.x,v.y,.02),(v.x,v.y,.54),.055,'AD855D',.046);rod((v.x,v.y,.46),(v.x,v.y,.49),.059,'E0BD82',n=9)
# A painted timber wind pump and lattice sails facing the camera.
hub=Vector(hd(windmill_site[0],windmill_site[1]+.36,2.03));x,y,_=hd(*windmill_site)
rod((x,y,.03),(x,y,1.70),.48,'EAD3A1',.27,n=10);rod((x,y,1.63),(x,y,2.08),.47,'609184',.05,n=10)
for dx in [-.40,.40]:
    for dy in [-.32,.32]:rod((x+dx,y+dy,0),(x+dx*.33,y+dy*.33,2.06),.08,'B58352',.057,n=7)
for z,width in [(.36,.38),(1.00,.28),(1.53,.19)]:
    for d in [-1,1]:rod((x-width,y+d*width,z),(x+width,y+d*width,z),.043,wood)
ball(tuple(hub),(.115,.115,.115),'B27E49')

# The soil blocks stay in the plate. Sprites are composited into these projected polygons.
PLOTS=[]; cx,cy,_=hd(.12,1.75); step=1.83
for row in range(3):
    for col in range(4):
        x=cx+(col-1.5)*step;y=cy+(row-1)*step;wid=1.69
        box((x,y,.007),(1.80,1.80,.115),'81984F',.105);box((x,y,.074),(wid,wid,.15),soil,.10)
        for j in range(4):
            offset=(j-1.5)*.35;ball((x+offset,y,.142),(.135,.715,.060),soil,ico=False,sub=1)
        for j in range(14):
            xx=x+rng.uniform(-.73,.73);yy=y+rng.uniform(-.73,.73);r=rng.uniform(.016,.045)
            ball((xx,yy,.16),(r,r*.76,r*.5),rng.choice(['875733','BA8552','97623A']),ico=True,sub=1)
        PLOTS.append((x,y,wid))

# Clay pots, garden crates and a farm produce stall.
def crate(x,y,z,w=.65,d=.48,h=.39):
    box((x,y,z+.04),(w,d,.075),'96754B',.02)
    for i in range(3):
        zz=z+.08+(i+.5)*(h-.06)/3
        for side in [-1,1]:
            box((x,y+side*d*.5,zz),(w,.055,(h-.06)/3-.017),'D8A46A' if i%2 else 'BE8D5A',.014)
            box((x+side*w*.5,y,zz),(.055,d,(h-.06)/3-.017),'CC9C62',.015)
    for xside in [-1,1]:
        for yside in [-1,1]:box((x+xside*(w/2-.055),y+yside*(d/2-.055),z+h*.50),(.07,.07,h),'9C7249',.015)
def stall(h,d):
    x,y,_=hd(h,d);box((x,y,.68),(1.36,.74,.13),'B18452',.04)
    for dx in [-.61,.61]:
        for dy in [-.30,.30]:box((x+dx,y+dy,.80),(.075,.075,1.60),'AC8055',.022)
    for j in range(7):
        xx=x+(j-3)*.23;shade='E9DDA5' if j%2 else '78A58C';box((xx,y,1.60),(.231,1.02,.085),shade,.025,(-.12,0,0));ball((xx,y-.50,1.55),(.115,.069,.123),shade)
    for j in range(2):
        xx=x+(j-.50)*.62;crate(xx,y-.01,.75,.54,.52,.19)
        for k in range(9):ball((xx+(k%3-1)*.142,y+(k//3-1)*.133,1.0+(.036 if k==4 else 0)),(.089,.078,.082),rng.choice(['D87049','E8884D']) if j==0 else rng.choice(['DEC356','EDCE6D']))
    crate(x-.94,y-.12,0,.5,.46,.35)
    for i in range(4):ball((x-.94+.12*cos(i*1.6),y-.12+.12*sin(i*1.6),.38),(.15,.14,.11),'9FB868',ico=True)
stall(*market_site)

def flower(x,y,z,size,col,angle=0):
    for i in range(5):
        a=i*pi*2/5+angle;ball((x+cos(a)*size*.51,y+sin(a)*size*.51,z),(size*.57,size*.39,size*.24),col,rot=(0,-.20,a),sub=1)
    ball((x,y,z+size*.13),(size*.32,size*.32,size*.29),'EFC357',sub=1)

def grass_tuft(h,d,size,col):
    x,y,_=hd(h,d);pts=[];faces=[]
    for j in range(5):
        a=j*2.4;w=.045*size;length=(.15+.085*(j%3))*size;k=len(pts);x0=x+.045*size*cos(a);y0=y+.045*size*sin(a)
        pts.extend([(x0+w*sin(a),y0-w*cos(a),0),(x0-w*sin(a),y0+w*cos(a),0),(x0+.11*size*cos(a),y0+.11*size*sin(a),length),(x0+.03*size*cos(a),y0+.03*size*sin(a),length*.44)]);faces.extend([(k,k+3,k+2),(k+3,k+1,k+2)])
    mesh_obj('Meadow blades',pts,faces,col)
for i in range(260):
    h=rng.uniform(-11,11);d=rng.uniform(-8.1,9)
    if abs(h)<4.4 and -2.0<d<5.5:continue
    if ((h-pond_site[0])/2.5)**2+((d-pond_site[1])/1.98)**2<1:continue
    if abs(d+4.7)<.57 or (5.15<h<7.2 and -4<d<5):continue
    grass_tuft(h,d,rng.uniform(.55,1.42),rng.choice(['81A850','92B255','9BBA5D','77A454']))
for h,d in [(-3.9,2.7),(-6.7,4.6),(-8,3.4),(-4.8,-3.4),(2.8,-4.1),(4.1,-2.1),(5.6,4.4),(3.9,6.0),(-3.1,5.8),(8.5,-2.0),(-1.2,-5.9),(-8.6,-2.2)]:
    for j in range(rng.randint(6,12)):
        x,y,_=hd(h+rng.uniform(-.45,.45),d+rng.uniform(-.30,.30));s=rng.uniform(.051,.10);hei=rng.uniform(.07,.18);rod((x,y,0),(x,y,hei),.009,'829B50');flower(x,y,hei,s,rng.choice(['FAE5A7','F7F0D4','E99B86']),rng.random()*2)

# Straw bales with cord, a little wheelbarrow and the hen yard.
def bale(h,d,angle):
    x,y,_=hd(h,d);box((x,y,.225),(.91,.54,.45),'DDB45F',.095,(0,0,angle));
    for along in [-.27,.27]:
        sx=x+along*cos(angle);sy=y+along*sin(angle);box((sx,sy,.225),(.042,.552,.461),'A98B53',.017,(0,0,angle))
for args in [(-4.35,-3.9,.4),(-4.95,-4.25,-.10),(3.85,-5.9,.18)]:bale(*args)

def hen(h,d,scale,ang):
    x,y,_=hd(h,d);s=scale;forward=Vector((cos(ang),sin(ang),0));body=Vector((x,y,.24*s));head=body+forward*.24*s+Vector((0,0,.18*s));ball(body,(.30*s,.22*s,.22*s),'F6E8CA',rot=(0,0,ang));ball(head,(.15*s,.14*s,.16*s),'FFEED2')
    for sign in [-1,1]:
        side=Vector((-forward.y,forward.x,0))*sign;wing=body+side*.16*s;ball(wing,(.185*s,.10*s,.14*s),'E7D5AE',rot=(0,-.27,ang));eye=head+side*.125*s+forward*.042*s+Vector((0,0,.032*s));ball(eye,(.022*s,)*3,'503E32');foot=body+side*.076*s;rod((foot.x,foot.y,.04),(foot.x,foot.y,.16*s),.019*s,'C9974F')
    for j in range(3):ball(head+Vector((0,0,.14*s))+forward*(j-1)*.055*s,(.048*s,.045*s,(.07+.018*j)*s),'C95E45');
    rod(head+forward*.11*s,head+forward*.245*s-Vector((0,0,.025*s)),.063*s,'DFAA51',.004,n=6)
    for j in [-1,0,1]:ball(body-forward*.24*s+Vector((j*.032*s,0,.105*s)),(.098*s,.068*s,.18*s),'EADBB9',rot=(.0,-.56,ang))
hen(-3.95,2.05,.86,-1.1);hen(-4.64,2.70,.67,.35);hen(4.30,-1.0,.70,2.4)

# A mail post near the lane and two tiny mushrooms among the meadow flowers.
x,y,_=hd(4.5,1.25);box((x,y,.49),(.105,.12,.98),'B48655',.025);box((x,y,1.05),(.43,.36,.30),'799E8D',.075);box((x,y-.18,1.05),(.33,.028,.22),'67907F',.04);box((x+.19,y,.20+1.04),(.04,.035,.23),'B7774E',.009);box((x+.24,y,1.32),(.12,.045,.065),'E6956B',.015)
for h,d in [(-8.6,4.7),(-8.4,4.5),(4.1,6.3),(4.25,6.1),(7.8,-2.4)]:
    x,y,_=hd(h,d);rod((x,y,.02),(x,y,.14),.040,'EDDFB1',.031);ball((x,y,.15),(.12,.115,.083),'E38F64',sub=1);ball((x-.03,y-.025,.22),(.025,.022,.012),'F4D8A1')

if portrait:
    # A stepping-stone walk crosses the foreground orchard. Leave a gate in the fence.
    fence(-6.2, 9.4, -2.2, 8.6, 5)
    fence(1.5, 8.9, 5.75, 9.8, 5)
    for i in range(18):
        d = 7.0 + i * .54
        h = -.47 + 1.16 * sin((d-8.4)*.53)
        x,y,_ = hd(h, d)
        ball((x,y,.026), (.28+rng.random()*.11,.20+rng.random()*.09,.067),
             rng.choice(['DAC69B','D8BD91','E1CA9E']), rot=(0,0,rng.random()*pi), ico=True)
    for i in range(125):
        h,d = rng.uniform(-7,7),rng.uniform(7.5,17)
        if abs(h+.47-1.16*sin((d-8.4)*.53))>.47:
            grass_tuft(h,d,rng.uniform(.65,1.5),rng.choice(['86A953','94B65A','80A652']))
    for h,d in [(-3.6,8.3),(2.2,9.15),(-1.9,11.65),(3.2,12.1),(-4.8,14.6)]:
        shrub(h-.48,d+.12,.39)
        for i in range(14):
            x,y,_=hd(h+rng.uniform(-.49,.49),d+rng.uniform(-.37,.37))
            flower(x,y,.11,rng.uniform(.075,.12),rng.choice(['FFF1C2','F5B18D','FBDF85']),rng.random()*pi)

bpy.context.view_layer.update()
mapping=[]
for x,y,w in PLOTS:
    poly=[proj((x+i*w*.5,y+j*w*.5,.15)) for i,j in [(-1,-1),(1,-1),(1,1),(-1,1)]]
    sprouts=[proj((x+i*.80,y+j*.76,.17)) for i,j in [(-.5,.5),(.5,.5),(-.5,-.5),(.5,-.5)]];sprouts.sort(key=lambda p:p[1]);mapping.append({'center':proj((x,y,.16)),'corners':poly,'plants':sprouts})
markers={'smoke':proj(smoke),'stall':proj(hd(*market_site,.82)),'cottage':proj(hd(*cottage_site,1.4)),'pond':proj(hd(*pond_site,.07)),'windmill':proj(hub),'dog':proj(hd(4.00,3.54,.05))}
orientation = '-portrait' if portrait else ''
plate = 'preview' if PREVIEW else 'full'
scene.render.image_settings.file_format = 'PNG'
scene.render.image_settings.color_mode = 'RGBA'
scene.render.film_transparent = True
scene.render.filepath = str(TEMP / f'plate{orientation}-{plate}.png')
print('Rendering', len(bpy.data.objects), 'objects', scene.render.filepath, flush=True)
bpy.ops.render.render(write_still=True)
if not PREVIEW:
    from backdrop import composite
    im = composite(Image.open(scene.render.filepath))
    im.save(ASSETS / f'meadow{orientation}.webp', 'WEBP', quality=93, method=6)
    camera = 'MeadowPortrait' if portrait else 'MeadowMap'
    data = {'size': [scene.render.resolution_x, scene.render.resolution_y],
            'plots': mapping, 'markers': markers}
    (ASSETS / f'map{orientation}.js').write_text(
        f'window.{camera} = ' + json.dumps(data, indent=2) + ';\n', encoding='utf-8')
    print('Saved field plate and hit map.', flush=True)
