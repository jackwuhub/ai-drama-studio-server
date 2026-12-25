from pathlib import Path
import cv2,numpy as np
from PIL import Image
root = Path(__file__).resolve().parent.parent / 'src'
src = str(root / 'palace-film.webp')
im=cv2.imread(src)
h,w=im.shape[:2]
# Outline of the foreground costume in the original 900-pixel composition.
points=[(694,84),(720,83),(748,96),(763,117),(762,146),(753,168),(759,192),(773,211),(780,238),(785,267),(788,295),(811,311),(825,342),(839,389),(856,442),(865,506),(375,506),(391,483),(372,484),(339,492),(304,480),(274,461),(242,463),(211,480),(232,448),(273,428),(312,417),(339,396),(385,382),(435,365),(482,356),(529,355),(572,342),(610,318),(631,286),(641,253),(648,221),(662,193),(675,180),(674,158),(667,143),(668,120),(680,99)]
p=np.array([(round(x*w/900),round(y*h/506)) for x,y in points],np.int32)
mask=np.zeros((h,w),np.uint8)
cv2.fillPoly(mask,[p],255)
kernel=cv2.getStructuringElement(cv2.MORPH_ELLIPSE,(19,19))
inner=cv2.erode(mask,kernel)
outer=cv2.dilate(mask,kernel)
gc=np.full((h,w),cv2.GC_BGD,np.uint8)
gc[outer>0]=cv2.GC_PR_BGD
gc[mask>0]=cv2.GC_PR_FGD
gc[inner>0]=cv2.GC_FGD
cv2.grabCut(im,gc,None,np.zeros((1,65),np.float64),np.zeros((1,65),np.float64),4,cv2.GC_INIT_WITH_MASK)
a=np.where((gc==cv2.GC_FGD)|(gc==cv2.GC_PR_FGD),255,0).astype(np.uint8)
a=cv2.GaussianBlur(a,(5,5),1)
fg=cv2.cvtColor(im,cv2.COLOR_BGR2BGRA);fg[:,:,3]=a
# Fill the area uncovered by the small parallax movement.
remove=cv2.dilate(a,cv2.getStructuringElement(cv2.MORPH_ELLIPSE,(9,9)))
bg=cv2.inpaint(im,remove,8,cv2.INPAINT_TELEA)
Image.fromarray(cv2.cvtColor(fg,cv2.COLOR_BGRA2RGBA)).save(root / 'palace-person.webp',quality=90,method=6)
Image.fromarray(cv2.cvtColor(bg,cv2.COLOR_BGR2RGB)).save(root / 'palace-background.webp',quality=88,method=6)
