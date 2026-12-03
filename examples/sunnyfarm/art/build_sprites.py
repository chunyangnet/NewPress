"""Render four growth stages, produce icons and farm tools on one transparent sheet."""
from studio import (ASSETS, TEMP, bpy, scene, cam, Vector, Matrix, Image, math, pi, sin, cos,
                    rng, box, ball, rod, line, mesh_obj, aim)

SIZE=256
TYPES=['carrot','tomato','corn','pumpkin','berry','wheat']
leaf_colors=['568943','6B9B43','83A743','4F9252','76AD55']

def leaf(root,angle,length,width,lift,col, droop=.12, serrate=False):
    x,y,z=root;verts=[];faces=[];mid=[]
    for j in range(11):
        t=j/10;v=sin(pi*t)**.80 if j not in (0,10) else .018
        w=width*v*(1-.18*(j%2) if serrate else 1);l=length*t
        p=Vector((x+l*cos(angle),y+l*sin(angle),z+lift*t+droop*sin(pi*t)));n=Vector((-sin(angle),cos(angle),0));b=p+Vector((0,0,v*.037));mid.append(tuple(b))
        verts.extend((tuple(p-n*w),tuple(b),tuple(p+n*w)))
        if j:
            k=3*j;faces.extend([(k-3,k,k+1,k-2),(k-2,k+1,k+2,k-1)])
    mesh_obj('Folded leaf',verts,faces,col,True)
    if width>.05:line(mid,.006,'94AF58')

def fern(root,angle,amount=.5):
    x,y,z=root;end=Vector((x+cos(angle)*amount*.50,y+sin(angle)*amount*.50,z+amount));rod(root,end,.018,'6B9A42',.008,n=7)
    for j in range(4):
        p=Vector(root).lerp(end,.24+j*.17);size=amount*(.35-.056*j)
        for side in [-1,1]:leaf(p,angle+side*.92,size,size*.24,size*.44,'65A049' if j%2 else '80AA47',.02)

def carrot(x,y,z,s,whole=False):
    # Rounded crown, a slightly crooked taper and short horizontal root scars.
    levels=[(-.49,.012),(-.36,.060),(-.21,.108),(.0,.162),(.13,.172),(.21,.123),(.245,.05)]
    verts=[];faces=[]
    for j,(zz,r) in enumerate(levels):
        for i in range(24):
            a=i*pi/12;verts.append((x+(cos(a)*r+.065*max(0,-zz)) *s,y+sin(a)*r*s,z+zz*s))
            if j:faces.append(((j-1)*24+i,(j-1)*24+(i+1)%24,j*24+(i+1)%24,j*24+i))
    mesh_obj('Sweet carrot',verts,faces,'F38B34',True)
    for j,(zz,r) in enumerate([(.10,.172),(-.02,.16),(-.14,.125),(-.27,.087)]):
        if not whole and zz < 0:continue
        line([(x+cos(-1.58+j*.28+t*.11)*r*s,y+sin(-1.58+j*.28+t*.11)*r*s,z+(zz-.014*sin(t*.3))*s) for t in range(7)],.011*s,'D37435')
    for j in range(6):fern((x,y,z+.212*s),j*2.4, s*(.45+.09*(j%3)))

def tomato_fruit(p,s):
    x,y,z=p;ball(p,(s,s*.96,s*.91),'E75E3F',sub=3)
    for i in range(5):leaf((x,y,z+s*.88),i*1.256+.2,s*.72,s*.14,-s*.12,'578443',.025*s)
    rod((x,y,z+s*.82),(x+.015,y,z+s*1.20),.022,'668844',.014,n=8)

def pumpkin(p,s):
    x,y,z=p
    for j in range(11):
        a=j*2*pi/11;ball((x+cos(a)*s*.43,y+sin(a)*s*.43,z+s*.44),(s*.57,s*.42,s*.52),'F1A13A' if j%4 else 'E99030',rot=(0,.07,a))
    rod((x,y,z+.83*s),(x+.048*s,y+.03*s,z+1.21*s),.092*s,'7E8847',.064*s,n=9);leaf((x,y,z+s*.94),.7,s*.54,s*.18,.095*s,'7A9548')

def berry(p,s):
    x,y,z=p;verts=[];faces=[];rings=13;segments=22
    for j in range(rings+1):
        v=j/rings;rr=max(.015,(sin(pi*v)**.74)*(.47+.55*v));
        for i in range(segments):
            a=i*2*pi/segments;verts.append((x+cos(a)*rr*s,y+sin(a)*rr*s,z+s*(v*1.7-.84)))
            if j:faces.append(((j-1)*segments+i,(j-1)*segments+(i+1)%segments,j*segments+(i+1)%segments,j*segments+i))
    mesh_obj('Strawberry',verts,faces,'D94D47',True)
    for j in range(26):
        t=.13+.72*(j/26);a=j*2.4;rr=(sin(pi*t)**.74)*(.47+.55*t);ball((x+cos(a)*rr*s,y+sin(a)*rr*s,z+s*(t*1.7-.84)),(.030*s,.026*s,.063*s),'F6CB78',sub=1)
    for i in range(5):leaf((x,y,z+s*.83),i*1.256,s*.73,s*.19,-s*.25,'5D8C41',.017)

def cob(p,s):
    x,y,z=p;ball((x,y,z+.32*s),(.135*s,.13*s,.33*s),'ECA83C')
    for row in range(9):
        t=(row+.5)/9;r=.126*(.93+.07*sin(pi*t))*(1-max(0,t-.70)*1.15)
        for j in range(9):
            a=j*pi*2/9+row*.048;ball((x+cos(a)*r*s,y+sin(a)*r*s,z+(row*.059+.091)*s),(.046*s,.049*s,.041*s),['FFCF52','F5B941','FAD467'][(j+row*2)%3],rot=(0,0,a),sub=1)
    for i,a in enumerate([-.35,2.35,3.55]):leaf((x,y,z+.032*s),a,(.22+.07*i)*s,.105*s,(.42+.04*i)*s,['739745','8FA84A','A6AF52'][i],.048)

def grain(p,s,ang):
    x,y,z=p;dx=.15*cos(ang)*s;dy=.15*sin(ang)*s
    rod(p,(x+dx,y+dy,z+.77*s),.018*s,'C9A34F',.01*s,n=7)
    for j in range(6):
        t=.5+j*.083;v=Vector((x+dx*t,y+dy*t,z+t*.77*s));side=(-1)**j;dr=Vector((cos(ang+.9)*side*.038*s,sin(ang+.9)*side*.038*s,.035*s));ob=ball(v+dr,(.043*s,.043*s,.094*s),'E5B749' if j%2 else 'EAC15A',sub=1);ob.rotation_euler=(dr*1.7+Vector((0,0,.04*s))).to_track_quat('Z','Y').to_euler();start=v+dr*1.85;rod(start,start+dr*.95+Vector((0,0,.084*s)),.006*s,'D8B158',.002*s,n=5)

def plant(kind,stage):
    if stage<=1:
        for j in range(3+stage*3):
            a=j*2.4+.42*kind;l=.19+.10*stage+.03*(j%2);leaf((0,0,.045),a,l,(.058+.033*stage) if kind not in (2,5) else .03,.13+.105*stage,leaf_colors[(j+kind)%5],.065,kind in [0,4])
        rod((0,0,0),(0,0,.13),.021,'819C49');return
    mature=stage==3
    if kind==0:
        if mature:carrot(0,0,.026,.95)
        else:
            for j in range(5):fern((0,0,0),j*2.4,.41+.06*(j%2))
    elif kind==1:
        rod((0,0,0),(.012,.018,.78),.031,'688843',.014,n=8)
        for j in range(9):
            a=j*2.4;z=.12+j*.064;l=.26+.08*sin(j*1.2);leaf((0,0,z),a,l,.08,.075,leaf_colors[j%5],.09,True)
        for i in range(4 if mature else 2):
            a=i*2.40-.8;rad=.225;p=(cos(a)*rad,sin(a)*rad,.23+.11*(i%2));rod((0,0,p[2]+.14),(p[0],p[1],p[2]+.07),.013,'658743');
            if mature:tomato_fruit(p,.137+.014*(i%2))
            else:ball(p,(.075,.077,.07),'A4B562')
    elif kind==2:
        rod((0,0,0),(0,0,1.01),.038,'91A343',.017)
        for i in range(9):leaf((0,0,.045+i*.079),i*2.4,.28+.06*sin(i),.079,.25+.055*(i%2),leaf_colors[i%5],.13)
        if mature:cob((.09,-.11,.34),.74);cob((-.11,.10,.47),.56)
        for i in range(5):rod((0,0,.96),(.08*cos(i*2.4),.08*sin(i*2.4),1.10+.04*(i%2)),.009,'C5A15F',.004)
    elif kind==3:
        for i in range(7):leaf((0,0,.024),i*2.4,.33+.08*(i%3),.17,.13,leaf_colors[i%5],.105,True)
        if mature:pumpkin((.035,-.01,.025),.32)
        else:pumpkin((.03,-.02,.045),.15)
    elif kind==4:
        for i in range(9):leaf((0,0,.043),i*2.4,.26+.048*(i%3),.127,.18+.045*(i%3),leaf_colors[i%5],.10,True)
        for i in range(4):
            a=i*2.4-.55;x=.26*cos(a);y=.26*sin(a)
            if mature:berry((x,y,.145+.025*(i%2)),.134)
            else:
                for j in range(5):ball((x+.032*cos(j*1.256),y+.032*sin(j*1.256),.21),(.037,.028,.021),'FFF1CE',sub=1)
                ball((x,y,.226),(.029,.029,.022),'E4B747',sub=1)
    elif kind==5:
        for i in range(9):
            a=i*2.4;x=.13*cos(a);y=.13*sin(a);s=.77+.10*(i%3)
            if mature:grain((x,y,.0),s,a)
            else:leaf((x,y,0),a,.15,.029,.50+(.12*(i%3)),'8BA443',.06)
        for i in range(4):leaf((0,0,.01),i*2.4,.17,.025,.31,'95A34B',.06)

def produce(i):
    if i==0:carrot(0,0,.51,1.04,True)
    elif i==1:tomato_fruit((-.12,.06,.25),.31);tomato_fruit((.26,-.13,.23),.225)
    elif i==2:cob((0,0,0),1.35)
    elif i==3:pumpkin((0,0,0),.52)
    elif i==4:berry((-.15,-.03,.31),.33);berry((.18,.12,.27),.24)
    else:
        for j in range(11):grain((.09*cos(j*2.4),.09*sin(j*2.4),.02),1.12+(j%3)*.055,j*2.4)
        for z in [.24,.27,.30]:rod((0,0,z),(0,0,z+.015),.115,'BC8450',n=18)

def basket(full=False):
    for j in range(7):
        z=.06+j*.054;rx=.33+.083*j/6;ry=.235+.061*j/6;pts=[(rx*cos(i*pi/32),ry*sin(i*pi/32),z+.014*sin(i*.98+j*pi)) for i in range(64)];line(pts,.036,'C38D52' if j%2 else 'D7A669',True)
    for i in range(19):
        a=i*2*pi/19;rod((.325*cos(a),.235*sin(a),.02),(.416*cos(a),.30*sin(a),.405),.023,'B7844D')
    line([(.393*cos(i*pi/32),0,.398+.48*sin(i*pi/32)) for i in range(33)],.044,'D5A163');ball((0,0,.035),(.33,.236,.029),'BA874E')
    if full:
        pumpkin((-.21,0,.27),.219);tomato_fruit((.07,-.065,.40),.134);tomato_fruit((.26,-.01,.40),.10)
        for i in range(6):leaf((.11,.12,.36),i*2.4,.15,.055,.28,'80A74F',.06)

def tool(i):
    if i==0:basket(False)
    if i==1:
        rod((0,0,.08),(0,0,.48),.269,'6CA69C',.223,n=32);rod((0,0,.07),(0,0,.102),.28,'558B82',n=32);rod((0,0,.47),(0,0,.497),.227,'CED4AA',n=32);ball((0,0,.498),(.17,.165,.026),'467A72');line([(-.22-.16*sin(t*pi/16),0,.17+.39*t/16) for t in range(17)],.048,'6C9E91');rod((.16,-.075,.14),(.49,-.21,.48),.094,'78AD9F',.058);rod((.48,-.20,.46),(.58,-.25,.55),.056,'B8B193',.106,n=18);line([(.21*cos(t*pi/18),.03,.49+.24*sin(t*pi/18)) for t in range(19)],.026,'91B8A5')
    if i==2:
        box((0,0,.31),(.48,.23,.62),'D6A665',.053,(0,-.14,0));box((-.034,-.014,.58),(.50,.245,.105),'BC894E',.03,(0,-.14,0));box((0,-.113,.33),(.325,.031,.314),'EEE0B1',.034,(0,-.14,0));rod((0,-.142,.22),(0,-.142,.38),.014,'6C934F');ball((.047,-.145,.38),(.071,.020,.044),'80A158',rot=(0,-.4,0));ball((-.052,-.145,.33),(.070,.020,.037),'6A994D',rot=(0,.55,0))
    if i==3:
        box((0,0,.11),(.64,.64,.20),'9B7048',.10);box((0,0,.21),(.68,.66,.13),'9EC46F',.096);rod((0,0,.24),(0,0,.65),.031,'719746');leaf((0,0,.37),3.9,.27,.115,.18,'72A44F',.052);leaf((0,0,.52),.50,.32,.132,.16,'8FB65E',.059)
    if i==4:
        box((0,0,.045),(.72,.54,.09),'A17D54');
        for j in range(3):
            for side in [-1,1]:
                box((0,side*.263,.12+j*.113),(.72,.045,.091),'C6A06B',.015);box((side*.349,0,.12+j*.113),(.046,.54,.092),'B99161',.015)
        for a in [-1,1]:
            for b in [-1,1]:box((a*.30,b*.22,.24),(.077,.077,.45),'A78154',.011)
    if i==5:basket(True)

cam.data.ortho_scale=12;scene.render.resolution_x=6*SIZE;scene.render.resolution_y=6*SIZE;scene.render.resolution_percentage=100;scene.render.film_transparent=True;scene.cycles.samples=28
scene.render.image_settings.color_mode='RGBA';scene.render.image_settings.file_format='PNG';bpy.context.view_layer.update()
quat=cam.rotation_euler.to_quaternion();right=quat@Vector((1,0,0));up=quat@Vector((0,1,0));origin=Vector((0,0,.25));cell=2.
for row in range(6):
    for col in range(6):
        before=set(scene.objects)
        if row<4:plant(col,row)
        elif row==4:produce(col)
        else:tool(col)
        obs=[o for o in scene.objects if o not in before];bpy.context.view_layer.update();pts=[o.matrix_world@Vector(p) for o in obs for p in o.bound_box]
        loX=min(v.dot(right) for v in pts);hiX=max(v.dot(right) for v in pts);loY=min(v.dot(up) for v in pts);hiY=max(v.dot(up) for v in pts)
        center=origin+right*((col-2.5)*cell)+up*((2.5-row)*cell)
        if row>=4:
            scale=min(1.67/(hiX-loX),1.68/(hiY-loY));offset=center-right*((loX+hiX)*.5*scale)-up*((loY+hiY)*.5*scale)
        else:
            scale=1.36;offset=center-up*.53
        tx=Matrix.Translation(offset)@Matrix.Scale(scale,4)
        # At harvest, the whole root is shown in the item icon.
        if row==3 and col==0:
            for o in obs:
                if o.data.name.startswith('Sweet carrot'):
                    for v in o.data.vertices:v.co.z=max(.003,v.co.z)
        for o in obs:o.matrix_world=tx@o.matrix_world
scene.render.filepath=str(TEMP/'atlas.png');print('Rendering produce atlas',len(scene.objects),flush=True);bpy.ops.render.render(write_still=True)
im=Image.open(scene.render.filepath);im.save(ASSETS/'atlas.webp','WEBP',quality=95,method=6)
print('Saved produce and tool atlas.',flush=True)
