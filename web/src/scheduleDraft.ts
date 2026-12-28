export function parseSchedule(input:string){
 const match=/^(每天|工作日)\s*(上午|下午|晚上|早上)?\s*(\d{1,2})(?:[:：](\d{2})|点(?:(\d{1,2})分?|半)?)\s*(.+)$/.exec(input.trim())
 if(!match)return
 const [,day,period,h,m,n,body]=match
 let hour=Number(h)
 const minute=Number(m??n??(input.includes('点半')?30:0))
 if(hour>23||minute>59||(period&&(hour<1||hour>12))||!body.trim())return
 if(period)hour=hour%12+(['下午','晚上'].includes(period)?12:0)
 const Kind=/^(运行|执行)?(项目)?测试$/.test(body)?'test':/^(运行|执行)?(项目)?构建$/.test(body)?'build':'ai'
 return {Weekdays:day==='工作日',At:[hour,minute].map(v=>String(v).padStart(2,'0')).join(':'),Kind,Text:Kind==='ai'?body:''}
}
